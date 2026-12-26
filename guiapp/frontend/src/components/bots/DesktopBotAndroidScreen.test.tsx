import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { ANDROID_FRAME_MISS_BEFORE_STALE, ANDROID_FRAME_POLL_MS, ANDROID_FRAME_SLOW_MS, ANDROID_KEY_CODES, ANDROID_TEXT_FLUSH_MS, ANDROID_WHEEL_FLUSH_MS, DesktopBotAndroidScreen, IOS_SIM_FRAME_POLL_MS, IOS_SIM_FRAME_SLOW_MS, wheelDeltaPixels, wheelSwipeGesture } from './DesktopBotAndroidScreen';
import { DesktopBotAndroidInput, DesktopBotDesktopFrame } from '../../../wailsjs/go/main/App';

vi.mock('../../../wailsjs/go/main/App', () => ({
    DesktopBotDesktopFrame: vi.fn(),
    DesktopBotAndroidInput: vi.fn(async () => ({ ok: true })),
    LogFrontendDiagnostic: vi.fn(async () => undefined),
}));

// The player is mocked so the test decides when the stream gives up. The
// button stands for the player reporting a stream that stays silent.
vi.mock('./DesktopBotH264Player', () => ({
    DesktopBotH264Player: ({ url, onStreamFailed, onDisconnect }: { url?: string; onStreamFailed?: (vnc: string) => void; onDisconnect?: () => void }) => (
        <>
            <button type="button" data-testid="desktop-bot-h264-player" data-stream-url={url || ''} onClick={() => onStreamFailed?.('')} />
            <button type="button" data-testid="desktop-bot-h264-disconnect" hidden onClick={() => onDisconnect?.()} />
        </>
    ),
}));

const labels = {
    fetching: '正在取得画面…',
    stale: '画面暂时刷新不了',
    deviceFallback: '屏幕',
    viewOnly: '仅观看',
    takeControl: '取得控制权',
    controlling: '控制中',
    back: '返回',
    home: '主页',
    expand: '放大',
    restore: '恢复',
    keyboard: '键盘输入',
    keyboardError: '输入没有送达设备',
};

const frame = (over: Partial<Awaited<ReturnType<typeof DesktopBotDesktopFrame>>> = {}) => ({
    desktop_state: 'running',
    desktop_type: 'android_phone',
    device_name: '手机',
    orientation_name: '竖屏',
    width: 1080,
    height: 2400,
    image_base64: 'aGVsbG8=',
    mime: 'image/jpeg',
    ...over,
});

// 2026-12-03 (unblock build): the in-flight-screencap resolvers in the stale
// tests are declared `(value: unknown) => void`, but a `new Promise(resolve
// => …)` returned from the DesktopBotDesktopFrame mock infers `resolve` as the
// frame-value type (the mock's Promise<Frame> return), which is not
// contravariantly assignable to a `unknown`-parameter function. Type them with
// the frame value type instead — same behavior, no `any`.
type FrameAwait = Awaited<ReturnType<typeof DesktopBotDesktopFrame>>;

// jsdom omits setPointerCapture / hasPointerCapture. `held` is whether the
// installed capture reports the pointer as captured.
function installPointerCapture(held: boolean): () => void {
    // Omit first: the DOM methods are required on HTMLElement, and the
    // intersection would keep them required, so `delete` on them would not
    // type-check. The props below are the optional overrides.
    const proto = HTMLElement.prototype as Omit<HTMLElement, 'setPointerCapture' | 'hasPointerCapture'> & {
        setPointerCapture?: (pointerId: number) => void;
        hasPointerCapture?: (pointerId: number) => boolean;
    };
    const previousSet = proto.setPointerCapture;
    const previousHas = proto.hasPointerCapture;
    proto.setPointerCapture = () => {
        if (!held) throw new Error('no capture');
    };
    proto.hasPointerCapture = () => held;
    return () => {
        if (previousSet) proto.setPointerCapture = previousSet;
        else delete proto.setPointerCapture;
        if (previousHas) proto.hasPointerCapture = previousHas;
        else delete proto.hasPointerCapture;
    };
}

beforeEach(() => {
    vi.mocked(DesktopBotDesktopFrame).mockReset();
    vi.mocked(DesktopBotAndroidInput).mockClear();
});

afterEach(() => {
    cleanup();
    vi.useRealTimers();
});

describe('DesktopBotAndroidScreen', () => {
    it('renders the polled frame with its device chips', async () => {
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        await waitFor(() => expect(screen.getByTestId('desktop-bot-android-frame')).toBeTruthy());
        const img = screen.getByTestId('desktop-bot-android-frame') as HTMLImageElement;
        expect(img.src).toContain('data:image/jpeg;base64,aGVsbG8=');
        expect(ANDROID_FRAME_POLL_MS).toBeLessThan(1500);
        expect(ANDROID_FRAME_POLL_MS).toBeGreaterThanOrEqual(200);
        expect(ANDROID_FRAME_POLL_MS).toBeLessThanOrEqual(300);
        expect(screen.getByText('手机')).toBeTruthy();
        expect(screen.getByText('1080×2400')).toBeTruthy();
    });

    it('paints the picture a stale answer carries', async () => {
        // A device that stopped refreshing still sends the last picture.
        // Dropping those bytes leaves the panel empty until the next
        // capture lands, so the tablet looked black on every reopen
        // (2026-12-06).
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame({ frame_state: 'stale', age_ms: 263828 }));
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        await waitFor(() => expect(screen.getByTestId('desktop-bot-android-frame')).toBeTruthy());
        const img = screen.getByTestId('desktop-bot-android-frame') as HTMLImageElement;
        expect(img.src).toContain('data:image/jpeg;base64,aGVsbG8=');
        // The picture is on screen, and the chip says it is not live.
        expect(screen.getByTestId('desktop-bot-android-stale')).toBeTruthy();
    });

    it('polls again well before the old 1500ms PNG interval', async () => {
        vi.useFakeTimers();
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        await act(async () => { await Promise.resolve(); });
        expect(vi.mocked(DesktopBotDesktopFrame)).toHaveBeenCalledTimes(1);
        await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS * 2); });
        expect(vi.mocked(DesktopBotDesktopFrame).mock.calls.length).toBeGreaterThanOrEqual(2);
    });

    it('keeps the last frame and does not show stale after one failed read', async () => {
        vi.useFakeTimers();
        expect(ANDROID_FRAME_MISS_BEFORE_STALE).toBeGreaterThanOrEqual(2);
        expect(ANDROID_FRAME_MISS_BEFORE_STALE).toBeLessThanOrEqual(3);
        vi.mocked(DesktopBotDesktopFrame)
            .mockResolvedValueOnce(frame())
            .mockRejectedValueOnce(new Error('down'))
            .mockResolvedValue(frame());
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        await act(async () => { await vi.advanceTimersByTimeAsync(0); });
        expect(screen.getByTestId('desktop-bot-android-frame')).toBeTruthy();
        await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
        // One misread keeps the picture and does not flash the red chip.
        expect(screen.getByTestId('desktop-bot-android-frame')).toBeTruthy();
        expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();
    });

    it('shows stale only after consecutive failed reads, and a good read clears it', async () => {
        vi.useFakeTimers();
        vi.mocked(DesktopBotDesktopFrame)
            .mockResolvedValueOnce(frame())
            .mockRejectedValueOnce(new Error('down'))
            .mockRejectedValueOnce(new Error('down again'))
            .mockResolvedValueOnce(frame({ image_base64: 'bmV4dA==' }))
            .mockRejectedValueOnce(new Error('one more'));
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        await act(async () => { await vi.advanceTimersByTimeAsync(0); });
        const img = screen.getByTestId('desktop-bot-android-frame') as HTMLImageElement;
        expect(img.src).toContain('aGVsbG8=');
        await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
        expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();
        expect(img.src).toContain('aGVsbG8=');
        await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
        expect(screen.getByTestId('desktop-bot-android-stale')).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-android-frame')).toBeTruthy();
        await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
        expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();
        expect((screen.getByTestId('desktop-bot-android-frame') as HTMLImageElement).src).toContain('bmV4dA==');
        // The good read cleared the miss count, so one more failure stays quiet.
        await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
        expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();
        expect((screen.getByTestId('desktop-bot-android-frame') as HTMLImageElement).src).toContain('bmV4dA==');
    });

    it('shows the stale chip when the reads fail even though the device said live', async () => {
        vi.useFakeTimers();
        // The device said the screen was live. Losing the reads is still a
        // broken picture, so the chip still comes on after the usual two
        // misses: the device's word is about the screen, not about the link.
        vi.mocked(DesktopBotDesktopFrame)
            .mockResolvedValueOnce(frame({ frame_state: 'live', frame_token: 'tok-1' }))
            .mockRejectedValueOnce(new Error('down'))
            .mockRejectedValueOnce(new Error('down again'))
            .mockResolvedValueOnce(frame({ frame_state: 'live', frame_token: 'tok-1' }));
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        await act(async () => { await vi.advanceTimersByTimeAsync(0); });
        await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
        expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();
        await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
        const stale = screen.getByTestId('desktop-bot-android-stale');
        expect(stale).toBeTruthy();
        // The alarm keeps the pill language on purpose; only the device
        // facts (name/resolution) dropped it.
        expect(stale.className).toContain('desktop-bot-android__chip');
        expect(stale.className).toContain('is-stale');
        await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
        expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();
    });

    it('shows the fetching placeholder while no frame has arrived', () => {
        vi.mocked(DesktopBotDesktopFrame).mockReturnValue(new Promise(() => undefined));
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        expect(screen.getByTestId('desktop-bot-android-loading').textContent).toContain('正在取得画面');
        expect(screen.queryByTestId('desktop-bot-android-frame')).toBeNull();
    });

    it('取得控制权 maps taps and drags onto device pixels', async () => {
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        // jsdom has no layout: the viewer reads the drawn rect for the
        // letterbox math. Half scale (1080×2400 shown at 540×1200).
        const rectSpy = vi.spyOn(HTMLImageElement.prototype, 'getBoundingClientRect').mockReturnValue({
            width: 540, height: 1200, left: 0, top: 0, right: 540, bottom: 1200, x: 0, y: 0, toJSON: () => ({}),
        } as DOMRect);
        try {
            render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
            const img = await screen.findByTestId('desktop-bot-android-frame');
            // Watch mode keeps the browser image menu. Controlling is a touch
            // surface, so that menu must not open over a gesture.
            expect(fireEvent.contextMenu(img)).toBe(true);
            // Watch-only by default: a press sends nothing.
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, clientX: 50, clientY: 50 });
            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 1, clientX: 52, clientY: 52 });
            expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();
            // Take control, then tap near the top-left. Half scale doubles
            // every client pixel onto the device frame.
            fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
            expect(fireEvent.contextMenu(img)).toBe(false);
            // A right-click is not a tap. Another pointer's release does not
            // finish the press that is still down.
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, button: 2, clientX: 10, clientY: 20 });
            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 1, button: 2, clientX: 12, clientY: 22 });
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 7, button: 0, clientX: 10, clientY: 20 });
            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 8, button: 0, clientX: 80, clientY: 80 });
            expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();
            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 7, button: 0, clientX: 12, clientY: 22 });
            await waitFor(() => expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledTimes(1));
            // The tap lands where the finger lifted.
            expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledWith('bot_1', { action: 'tap', x: 24, y: 44 });
            // Six CSS pixels is a steady click. At half scale that is 12
            // device pixels, which must still be a tap at the lift point.
            vi.mocked(DesktopBotAndroidInput).mockClear();
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 10, clientY: 20 });
            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 16, clientY: 22 });
            await waitFor(() => expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledTimes(1));
            expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledWith('bot_1', { action: 'tap', x: 32, y: 44 });
            // Past the glass threshold it is a swipe, even though the device
            // delta is only a couple dozen pixels.
            vi.mocked(DesktopBotAndroidInput).mockClear();
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 10, clientY: 20 });
            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 21, clientY: 20 });
            await waitFor(() => expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledTimes(1));
            expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledWith('bot_1', {
                action: 'swipe', x1: 20, y1: 40, x2: 42, y2: 40, duration_ms: expect.any(Number),
            });
            // A long drag becomes a swipe with the gesture's duration.
            vi.mocked(DesktopBotAndroidInput).mockClear();
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, clientX: 100, clientY: 100 });
            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 1, clientX: 200, clientY: 300 });
            await waitFor(() => expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledTimes(1));
            const swipe = vi.mocked(DesktopBotAndroidInput).mock.calls[0][1] as Record<string, unknown>;
            expect(swipe.action).toBe('swipe');
            expect(swipe.x1).toBe(200);
            expect(swipe.y1).toBe(200);
            expect(swipe.x2).toBe(400);
            expect(swipe.y2).toBe(600);
            expect(Number(swipe.duration_ms)).toBeGreaterThanOrEqual(120);
        } finally {
            rectSpy.mockRestore();
        }
    });

    it('letterboxes on both axes when the box aspect differs from the frame', async () => {
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        // 600×500 showing 1080×2400: height-limited (scale 0.2083, drawn
        // 225×500, left margin 187.5). A width-only scale would overshoot.
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
            const img = await screen.findByTestId('desktop-bot-android-frame');
            const rectSpy = vi.spyOn(img, 'getBoundingClientRect').mockReturnValue({
                width: 600, height: 500, left: 0, top: 0, right: 600, bottom: 500, x: 0, y: 0, toJSON: () => ({}),
            } as DOMRect);
        try {
            fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, clientX: 400, clientY: 125 });
            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 1, clientX: 402, clientY: 127 });
            await waitFor(() => expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledTimes(1));
            expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledWith('bot_1', { action: 'tap', x: 1029, y: 609 });
            // A press on the black bar starts nothing. A drag that runs off
            // the bitmap clamps to the edge instead of being dropped.
            vi.mocked(DesktopBotAndroidInput).mockClear();
            // jsdom has no pointer capture. Install it so a miss can be told
            // from a hit; the component already tolerates the method missing.
            const capture = vi.fn();
            HTMLImageElement.prototype.setPointerCapture = capture;
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, clientX: 10, clientY: 250 });
            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 1, clientX: 12, clientY: 252 });
            expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();
            // A press on the black bars must not take the pointer from 恢复.
            expect(capture).not.toHaveBeenCalled();
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, clientX: 200, clientY: 250 });
            expect(capture).toHaveBeenCalledTimes(1);
            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 1, clientX: 10, clientY: 250 });
            await waitFor(() => expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledTimes(1));
            const swipe = vi.mocked(DesktopBotAndroidInput).mock.calls[0][1] as Record<string, unknown>;
            expect(swipe).toMatchObject({ action: 'swipe', x1: 60, y1: 1200, x2: 0, y2: 1200 });
            expect(Number(swipe.duration_ms)).toBeGreaterThanOrEqual(120);
        } finally {
            rectSpy.mockRestore();
            delete (HTMLImageElement.prototype as unknown as Record<string, unknown>)['setPointerCapture'];
        }
    });

    it('maps a touch onto the screencap pixels when they differ from the reported size', async () => {
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        // Reported profile is still 1080×2400. The decoded bitmap is a
        // rotated 800×400, drawn into a square. object-fit letterboxes on
        // the bitmap, so the touch has to use that size too.
        const rectSpy = vi.spyOn(HTMLImageElement.prototype, 'getBoundingClientRect').mockReturnValue({
            width: 400, height: 400, left: 0, top: 0, right: 400, bottom: 400, x: 0, y: 0, toJSON: () => ({}),
        } as DOMRect);
        const widthSpy = vi.spyOn(HTMLImageElement.prototype, 'naturalWidth', 'get').mockReturnValue(800);
        const heightSpy = vi.spyOn(HTMLImageElement.prototype, 'naturalHeight', 'get').mockReturnValue(400);
        try {
            render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
            const img = await screen.findByTestId('desktop-bot-android-frame');
            // The chip keeps the size the frame answer reported.
            expect(screen.getByText('1080×2400')).toBeTruthy();
            fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 200, clientY: 100 });
            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 202, clientY: 102 });
            await waitFor(() => expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledTimes(1));
            expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledWith('bot_1', { action: 'tap', x: 404, y: 4 });
        } finally {
            rectSpy.mockRestore();
            widthSpy.mockRestore();
            heightSpy.mockRestore();
        }
    });

    it('holds the picture until the finger lifts, then paints the screencap that arrived', async () => {
        vi.useFakeTimers({ toFake: ['setTimeout', 'setInterval', 'clearTimeout', 'clearInterval'] });
        let release: (value: FrameAwait) => void = () => {};
        vi.mocked(DesktopBotDesktopFrame)
            .mockResolvedValueOnce(frame({ image_base64: 'Zmlyc3Q=', device_name: '甲' }))
            .mockImplementationOnce(() => new Promise(resolve => { release = resolve; }));
        const rectSpy = vi.spyOn(HTMLImageElement.prototype, 'getBoundingClientRect').mockReturnValue({
            width: 540, height: 1200, left: 0, top: 0, right: 540, bottom: 1200, x: 0, y: 0, toJSON: () => ({}),
        } as DOMRect);
        try {
            render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            const img = screen.getByTestId('desktop-bot-android-frame');
            expect(img.getAttribute('src')).toContain('Zmlyc3Q=');
            fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 10, clientY: 20 });

            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
            await act(async () => {
                release(frame({ image_base64: 'c2Vjb25k', device_name: '乙' }));
                await vi.advanceTimersByTimeAsync(0);
            });
            expect(img.getAttribute('src')).toContain('Zmlyc3Q=');
            expect(screen.queryByText('乙')).toBeNull();

            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 12, clientY: 22 });
            expect(img.getAttribute('src')).toContain('c2Vjb25k');
            expect(screen.getByText('乙')).toBeTruthy();
            expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledTimes(1);
            expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledWith('bot_1', { action: 'tap', x: 24, y: 44 });
        } finally {
            release(frame());
            rectSpy.mockRestore();
            vi.useRealTimers();
        }
    });

    it('sends the token of the held picture while the finger is down', async () => {
        vi.useFakeTimers({ toFake: ['setTimeout', 'setInterval', 'clearTimeout', 'clearInterval'] });
        vi.mocked(DesktopBotDesktopFrame)
            .mockResolvedValueOnce(frame({ image_base64: 'Zmlyc3Q=', frame_token: 'tok-1' }))
            .mockResolvedValueOnce(frame({ image_base64: 'c2Vjb25k', frame_token: 'tok-2' }))
            .mockResolvedValue(frame({ image_base64: 'dGhpcmQ=', frame_token: 'tok-3' }));
        const rectSpy = vi.spyOn(HTMLImageElement.prototype, 'getBoundingClientRect').mockReturnValue({
            width: 540, height: 1200, left: 0, top: 0, right: 540, bottom: 1200, x: 0, y: 0, toJSON: () => ({}),
        } as DOMRect);
        try {
            render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            const img = screen.getByTestId('desktop-bot-android-frame');
            fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 10, clientY: 20 });

            // The second picture arrives while the finger is down: it is held
            // back, not painted.
            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
            expect(img.getAttribute('src')).toContain('Zmlyc3Q=');

            // The next poll asks for the picture the device holds now, which
            // is the held one. The token of the picture that was on screen
            // before the press would make the device send the whole frame
            // again on every tick of the drag.
            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
            const calls = vi.mocked(DesktopBotDesktopFrame).mock.calls;
            expect(calls.length).toBeGreaterThanOrEqual(3);
            expect(calls[0][1]).toBe('');
            expect(calls[1][1]).toBe('tok-1');
            expect(calls[2][1]).toBe('tok-2');
        } finally {
            rectSpy.mockRestore();
            vi.useRealTimers();
        }
    });

    it('drops a touch-held screencap when a later poll matches the picture on screen', async () => {
        vi.useFakeTimers({ toFake: ['setTimeout', 'setInterval', 'clearTimeout', 'clearInterval'] });
        vi.mocked(DesktopBotDesktopFrame)
            .mockResolvedValueOnce(frame({ image_base64: 'Zmlyc3Q=', device_name: '甲' }))
            .mockResolvedValueOnce(frame({ image_base64: 'c2Vjb25k', device_name: '乙' }))
            .mockResolvedValue(frame({ image_base64: 'Zmlyc3Q=', device_name: '甲' }));
        const rectSpy = vi.spyOn(HTMLImageElement.prototype, 'getBoundingClientRect').mockReturnValue({
            width: 540, height: 1200, left: 0, top: 0, right: 540, bottom: 1200, x: 0, y: 0, toJSON: () => ({}),
        } as DOMRect);
        try {
            render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            const img = screen.getByTestId('desktop-bot-android-frame');
            expect(img.getAttribute('src')).toContain('Zmlyc3Q=');
            fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 10, clientY: 20 });

            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
            expect(img.getAttribute('src')).toContain('Zmlyc3Q=');
            expect(screen.queryByText('乙')).toBeNull();

            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 12, clientY: 22 });
            expect(img.getAttribute('src')).toContain('Zmlyc3Q=');
            expect(screen.queryByText('乙')).toBeNull();
            expect(screen.getByText('甲')).toBeTruthy();
        } finally {
            rectSpy.mockRestore();
            vi.useRealTimers();
        }
    });

    it('shows the waiting screencap when control is given back, then keeps polling', async () => {
        vi.useFakeTimers({ toFake: ['setTimeout', 'setInterval', 'clearTimeout', 'clearInterval'] });
        vi.mocked(DesktopBotDesktopFrame)
            .mockResolvedValueOnce(frame({ image_base64: 'Zmlyc3Q=', device_name: '甲' }))
            .mockResolvedValueOnce(frame({ image_base64: 'c2Vjb25k', device_name: '乙' }))
            .mockResolvedValue(frame({ image_base64: 'dGhpcmQ=', device_name: '丙' }));
        const rectSpy = vi.spyOn(HTMLImageElement.prototype, 'getBoundingClientRect').mockReturnValue({
            width: 540, height: 1200, left: 0, top: 0, right: 540, bottom: 1200, x: 0, y: 0, toJSON: () => ({}),
        } as DOMRect);
        try {
            render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            const img = screen.getByTestId('desktop-bot-android-frame');
            expect(img.getAttribute('src')).toContain('Zmlyc3Q=');
            fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 10, clientY: 20 });

            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
            expect(img.getAttribute('src')).toContain('Zmlyc3Q=');
            expect(screen.queryByText('乙')).toBeNull();

            fireEvent.click(screen.getByTestId('desktop-bot-android-watch-only'));
            expect(img.getAttribute('src')).toContain('c2Vjb25k');
            expect(screen.getByText('乙')).toBeTruthy();
            expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();

            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
            expect(img.getAttribute('src')).toContain('dGhpcmQ=');
            expect(screen.getByText('丙')).toBeTruthy();
            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 80, clientY: 80 });
            expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();
        } finally {
            rectSpy.mockRestore();
            vi.useRealTimers();
        }
    });

    it('does not freeze the picture when a press leaves the bitmap without capture', async () => {
        vi.useFakeTimers({ toFake: ['setTimeout', 'setInterval', 'clearTimeout', 'clearInterval'] });
        // jsdom has no pointer-capture methods. Install a capture that fails
        // so leaving the bitmap is the missed-lift path, including the day
        // jsdom grows the real methods.
        const restoreCapture = installPointerCapture(false);
        vi.mocked(DesktopBotDesktopFrame)
            .mockResolvedValueOnce(frame({ image_base64: 'Zmlyc3Q=', device_name: '甲' }))
            .mockResolvedValueOnce(frame({ image_base64: 'c2Vjb25k', device_name: '乙' }))
            .mockResolvedValue(frame({ image_base64: 'dGhpcmQ=', device_name: '丙' }));
        const rectSpy = vi.spyOn(HTMLImageElement.prototype, 'getBoundingClientRect').mockReturnValue({
            width: 540, height: 1200, left: 0, top: 0, right: 540, bottom: 1200, x: 0, y: 0, toJSON: () => ({}),
        } as DOMRect);
        try {
            render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            const img = screen.getByTestId('desktop-bot-android-frame');
            fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 10, clientY: 20 });

            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
            expect(img.getAttribute('src')).toContain('Zmlyc3Q=');

            fireEvent.pointerLeave(img, { pointerId: 1 });
            expect(img.getAttribute('src')).toContain('c2Vjb25k');
            expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();

            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
            expect(img.getAttribute('src')).toContain('dGhpcmQ=');
            expect(screen.getByText('丙')).toBeTruthy();
        } finally {
            restoreCapture();
            rectSpy.mockRestore();
            vi.useRealTimers();
        }
    });

    it('keeps a captured drag across the bitmap edge and paints when that capture is lost', async () => {
        vi.useFakeTimers({ toFake: ['setTimeout', 'setInterval', 'clearTimeout', 'clearInterval'] });
        const restoreCapture = installPointerCapture(true);
        vi.mocked(DesktopBotDesktopFrame)
            .mockResolvedValueOnce(frame({ image_base64: 'Zmlyc3Q=', device_name: '甲' }))
            .mockResolvedValueOnce(frame({ image_base64: 'c2Vjb25k', device_name: '乙' }))
            .mockResolvedValue(frame({ image_base64: 'dGhpcmQ=', device_name: '丙' }));
        const rectSpy = vi.spyOn(HTMLImageElement.prototype, 'getBoundingClientRect').mockReturnValue({
            width: 540, height: 1200, left: 0, top: 0, right: 540, bottom: 1200, x: 0, y: 0, toJSON: () => ({}),
        } as DOMRect);
        try {
            render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            const img = screen.getByTestId('desktop-bot-android-frame');
            fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 10, clientY: 20 });

            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
            fireEvent.pointerLeave(img, { pointerId: 1 });
            expect(img.getAttribute('src')).toContain('Zmlyc3Q=');
            expect(screen.queryByText('乙')).toBeNull();

            fireEvent.lostPointerCapture(img, { pointerId: 1 });
            expect(img.getAttribute('src')).toContain('c2Vjb25k');
            expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();

            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
            expect(img.getAttribute('src')).toContain('dGhpcmQ=');
        } finally {
            restoreCapture();
            rectSpy.mockRestore();
            vi.useRealTimers();
        }
    });

    it('shows the screencap a touch was holding when the window is hidden', async () => {
        vi.useFakeTimers({ toFake: ['setTimeout', 'setInterval', 'clearTimeout', 'clearInterval'] });
        vi.mocked(DesktopBotDesktopFrame)
            .mockResolvedValueOnce(frame({ image_base64: 'Zmlyc3Q=', device_name: '甲' }))
            .mockResolvedValueOnce(frame({ image_base64: 'c2Vjb25k', device_name: '乙' }))
            .mockResolvedValue(frame({ image_base64: 'dGhpcmQ=', device_name: '丙' }));
        const rectSpy = vi.spyOn(HTMLImageElement.prototype, 'getBoundingClientRect').mockReturnValue({
            width: 540, height: 1200, left: 0, top: 0, right: 540, bottom: 1200, x: 0, y: 0, toJSON: () => ({}),
        } as DOMRect);
        const hidden = vi.spyOn(Document.prototype, 'hidden', 'get').mockReturnValue(false);
        try {
            render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            const img = screen.getByTestId('desktop-bot-android-frame');
            fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 10, clientY: 20 });
            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
            expect(img.getAttribute('src')).toContain('Zmlyc3Q=');

            hidden.mockReturnValue(true);
            await act(async () => {
                document.dispatchEvent(new Event('visibilitychange'));
            });
            expect(img.getAttribute('src')).toContain('c2Vjb25k');
            expect(screen.getByText('乙')).toBeTruthy();
            expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();

            hidden.mockReturnValue(false);
            await act(async () => {
                document.dispatchEvent(new Event('visibilitychange'));
                await vi.advanceTimersByTimeAsync(0);
            });
            expect(img.getAttribute('src')).toContain('dGhpcmQ=');
            expect(screen.getByText('丙')).toBeTruthy();
            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 80, clientY: 80 });
            expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();
        } finally {
            hidden.mockRestore();
            rectSpy.mockRestore();
            vi.useRealTimers();
        }
    });

    it('a press on the black bars does not drop a touch already holding the picture', async () => {
        vi.useFakeTimers({ toFake: ['setTimeout', 'setInterval', 'clearTimeout', 'clearInterval'] });
        vi.mocked(DesktopBotDesktopFrame)
            .mockResolvedValueOnce(frame({ image_base64: 'Zmlyc3Q=', device_name: '甲' }))
            .mockResolvedValue(frame({ image_base64: 'c2Vjb25k', device_name: '乙' }));
        // 600×500 showing 1080×2400 letterboxes on the left. x=10 is the bar.
        const rectSpy = vi.spyOn(HTMLImageElement.prototype, 'getBoundingClientRect').mockReturnValue({
            width: 600, height: 500, left: 0, top: 0, right: 600, bottom: 500, x: 0, y: 0, toJSON: () => ({}),
        } as DOMRect);
        try {
            render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            const img = screen.getByTestId('desktop-bot-android-frame');
            fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 300, clientY: 250 });
            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
            expect(img.getAttribute('src')).toContain('Zmlyc3Q=');

            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 10, clientY: 250 });
            expect(img.getAttribute('src')).toContain('Zmlyc3Q=');
            expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();

            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 300, clientY: 250 });
            expect(img.getAttribute('src')).toContain('c2Vjb25k');
            expect(screen.getByText('乙')).toBeTruthy();
        } finally {
            rectSpy.mockRestore();
            vi.useRealTimers();
        }
    });

    it('the desktop keyboard types into the device', async () => {
        vi.useFakeTimers();
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        await act(async () => { await vi.advanceTimersByTimeAsync(0); });
        // Watch-only has no keyboard: the picture is only a picture.
        expect(screen.queryByTestId('desktop-bot-android-keyboard')).toBeNull();
        fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
        const keyboard = screen.getByTestId('desktop-bot-android-keyboard') as HTMLInputElement;
        fireEvent.change(keyboard, { target: { value: 'hello' } });
        // Nothing goes out while the typist is still typing.
        expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();
        await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_TEXT_FLUSH_MS); });
        expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledWith('bot_1', { action: 'text', text: 'hello' });
    });

    it('carries a composed Chinese word as one text', async () => {
        vi.useFakeTimers();
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        await act(async () => { await vi.advanceTimersByTimeAsync(0); });
        fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
        const keyboard = screen.getByTestId('desktop-bot-android-keyboard') as HTMLInputElement;
        // The desktop IME composed a word: it sits in the input until the
        // composition ends.
        keyboard.value = '你好';
        fireEvent.compositionEnd(keyboard, { data: '你好' });
        await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_TEXT_FLUSH_MS + 1); });
        expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledWith('bot_1', { action: 'text', text: '你好' });
    });

    it('names the control keys the way the browser reports them', () => {
        // The map is keyed by KeyboardEvent.key. A key the browser spells
        // differently never reaches the device.
        expect(ANDROID_KEY_CODES.Home).toBe(122);
        expect(ANDROID_KEY_CODES.End).toBe(123);
        expect(ANDROID_KEY_CODES.Enter).toBe(66);
        expect(ANDROID_KEY_CODES.Backspace).toBe(67);
        expect(ANDROID_KEY_CODES.ArrowUp).toBe(19);
        // The device route refuses a code above 500.
        for (const code of Object.values(ANDROID_KEY_CODES)) {
            expect(code).toBeLessThanOrEqual(500);
        }
    });

    it('sends a composed Chinese word without waiting for the typing pause', async () => {
        vi.useFakeTimers();
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        await act(async () => { await vi.advanceTimersByTimeAsync(0); });
        fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
        const keyboard = screen.getByTestId('desktop-bot-android-keyboard') as HTMLInputElement;
        keyboard.value = '你好';
        fireEvent.compositionEnd(keyboard, { data: '你好' });
        // The word is complete: it goes out on the composition, not after
        // the pause that ends a typing burst.
        await act(async () => { await vi.advanceTimersByTimeAsync(1); });
        expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledWith('bot_1', { action: 'text', text: '你好' });
    });

    it('maps a control key to an Android keyevent and keeps the order', async () => {
        vi.useFakeTimers();
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        await act(async () => { await vi.advanceTimersByTimeAsync(0); });
        fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
        const keyboard = screen.getByTestId('desktop-bot-android-keyboard');
        fireEvent.change(keyboard, { target: { value: 'ab' } });
        fireEvent.keyDown(keyboard, { key: 'Enter' });
        await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_TEXT_FLUSH_MS); });
        // The characters typed so far go first: the device must see them
        // before the key that follows them.
        expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenNthCalledWith(1, 'bot_1', { action: 'text', text: 'ab' });
        expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenNthCalledWith(2, 'bot_1', { action: 'key', code: 66 });
    });

    it('shows the chip when a keystroke did not reach the device', async () => {
        vi.useFakeTimers();
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        vi.mocked(DesktopBotAndroidInput).mockRejectedValueOnce(new Error('android text input needs the ADBKeyBoard IME'));
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        await act(async () => { await vi.advanceTimersByTimeAsync(0); });
        fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
        const keyboard = screen.getByTestId('desktop-bot-android-keyboard');
        fireEvent.change(keyboard, { target: { value: '你好' } });
        await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_TEXT_FLUSH_MS); });
        await act(async () => { await Promise.resolve(); });
        const chip = screen.getByTestId('desktop-bot-android-keyboard-error');
        expect(chip.textContent).toContain('输入没有送达设备');
        expect(chip.getAttribute('title')).toContain('ADBKeyBoard');
    });

    it('back and home send their keyevents while controlling', async () => {
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        await screen.findByTestId('desktop-bot-android-frame');
        fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
        fireEvent.click(screen.getByTestId('desktop-bot-android-key-back'));
        fireEvent.click(screen.getByTestId('desktop-bot-android-key-home'));
        await waitFor(() => expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledTimes(2));
        expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenNthCalledWith(1, 'bot_1', { action: 'key', code: 4 });
        expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenNthCalledWith(2, 'bot_1', { action: 'key', code: 3 });
    });

    it('enlarges the picture from the corner and from taking control, then restores it', async () => {
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        const { container } = render(
            <div>
                <button type="button" data-testid="behind">后面</button>
                <DesktopBotAndroidScreen botId="bot_1" labels={labels} />
            </div>,
        );
        const shell = await screen.findByTestId('desktop-bot-android-screen');
        expect(shell.className).not.toContain('is-expanded');
        const expand = screen.getByTestId('desktop-bot-android-expand');
        expect(expand.getAttribute('aria-label')).toBe('放大');
        expect(shell.querySelector('.desktop-bot-android__picture')?.contains(expand)).toBe(true);

        fireEvent.click(expand);
        expect(shell.className).toContain('is-expanded');
        expect(screen.queryByTestId('desktop-bot-android-expand')).toBeNull();
        const restore = screen.getByTestId('desktop-bot-android-restore');
        expect(restore.textContent).toContain('恢复');
        expect(screen.getByText('1080×2400')).toBeTruthy();
        expect(screen.getByTestId('desktop-bot-android-watch-only').getAttribute('aria-pressed')).toBe('true');
        expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();
        expect((screen.getByTestId('behind') as HTMLButtonElement).inert).toBe(true);

        fireEvent.click(restore);
        expect(shell.className).not.toContain('is-expanded');
        expect(screen.getByTestId('desktop-bot-android-expand')).toBeTruthy();
        expect((screen.getByTestId('behind') as HTMLButtonElement).inert).toBe(false);

        fireEvent.click(screen.getByTestId('desktop-bot-android-expand'));
        expect(shell.className).toContain('is-expanded');
        fireEvent.keyDown(window, { key: 'Escape' });
        expect(shell.className).not.toContain('is-expanded');

        const field = document.createElement('input');
        container.appendChild(field);
        fireEvent.click(screen.getByTestId('desktop-bot-android-expand'));
        fireEvent.keyDown(field, { key: 'Escape' });
        expect(shell.className).toContain('is-expanded');

        const dialog = document.createElement('div');
        dialog.setAttribute('role', 'dialog');
        const dialogBtn = document.createElement('button');
        dialog.appendChild(dialogBtn);
        container.appendChild(dialog);
        fireEvent.keyDown(dialogBtn, { key: 'Escape' });
        expect(shell.className).toContain('is-expanded');
        dialog.remove();

        const handled = new KeyboardEvent('keydown', { key: 'Escape', cancelable: true, bubbles: true });
        handled.preventDefault();
        window.dispatchEvent(handled);
        expect(shell.className).toContain('is-expanded');

        fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
        expect(shell.className).toContain('is-expanded');
        expect(screen.getByTestId('desktop-bot-android-take-control').getAttribute('aria-pressed')).toBe('true');
        expect(screen.getByTestId('desktop-bot-android-key-back')).toBeTruthy();
        fireEvent.click(screen.getByTestId('desktop-bot-android-watch-only'));
        expect(screen.getByTestId('desktop-bot-android-watch-only').getAttribute('aria-pressed')).toBe('true');
        expect(shell.className).toContain('is-expanded');
        expect(screen.queryByTestId('desktop-bot-android-key-back')).toBeNull();

        fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
        fireEvent.click(screen.getByTestId('desktop-bot-android-restore'));
        expect(shell.className).not.toContain('is-expanded');
        expect(screen.getByTestId('desktop-bot-android-take-control').textContent).toBe('控制中');
        expect(screen.getByTestId('desktop-bot-android-key-home')).toBeTruthy();
    });

    it('drops an enlarged picture when the bot changes', async () => {
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame({ device_name: '平板', width: 1600, height: 2560 }));
        const { rerender } = render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        await screen.findByTestId('desktop-bot-android-frame');
        expect(screen.getByText('1600×2560')).toBeTruthy();
        fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
        expect(screen.getByTestId('desktop-bot-android-take-control').textContent).toBe('控制中');
        rerender(<DesktopBotAndroidScreen botId="bot_2" labels={labels} />);
        // The previous phone is gone before the next frame arrives.
        expect(screen.getByTestId('desktop-bot-android-screen').className).not.toContain('is-expanded');
        expect(screen.queryByTestId('desktop-bot-android-frame')).toBeNull();
        expect(screen.queryByText('1600×2560')).toBeNull();
        expect(screen.getByTestId('desktop-bot-android-watch-only').getAttribute('aria-pressed')).toBe('true');
        expect(screen.queryByTestId('desktop-bot-android-key-back')).toBeNull();
        await waitFor(() => expect(screen.getByTestId('desktop-bot-android-expand')).toBeTruthy());
        expect(screen.getByTestId('desktop-bot-android-screen').className).not.toContain('is-expanded');
    });

    it('does not mark a touch-held screencap stale while frames keep arriving', async () => {
        vi.useFakeTimers();
        let n = 0;
        vi.mocked(DesktopBotDesktopFrame).mockImplementation(async () => {
            n += 1;
            return frame({ image_base64: n === 1 ? 'aGVsbG8=' : `aGVsZ${n}` });
        });
        const rectSpy = vi.spyOn(HTMLImageElement.prototype, 'getBoundingClientRect').mockReturnValue({
            width: 540, height: 1200, left: 0, top: 0, right: 540, bottom: 1200, x: 0, y: 0, toJSON: () => ({}),
        } as DOMRect);
        try {
            render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            const img = screen.getByTestId('desktop-bot-android-frame') as HTMLImageElement;
            expect(img.src).toContain('aGVsbG8=');
            fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 40, clientY: 40 });
            // Longer than a healthy capture, with a new JPEG on every poll.
            // Those frames wait for the lift, so the picture on screen is the
            // first one, and the pipeline is still alive.
            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_SLOW_MS + ANDROID_FRAME_POLL_MS); });
            expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();
            expect(img.parentElement?.className || '').not.toContain('is-stale');
            expect(img.src).toContain('aGVsbG8=');
            expect(n).toBeGreaterThan(2);
            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 80, clientY: 80 });
            expect(img.src).not.toContain('aGVsbG8=');
            expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();
        } finally {
            rectSpy.mockRestore();
        }
    });

    it('marks a shown picture stale when the next screencap outlives a healthy capture', async () => {
        vi.useFakeTimers({ toFake: ['setTimeout', 'setInterval', 'clearTimeout', 'clearInterval'] });
        let release: (value: FrameAwait) => void = () => {};
        vi.mocked(DesktopBotDesktopFrame)
            .mockResolvedValueOnce(frame())
            .mockImplementationOnce(() => new Promise(resolve => { release = resolve; }));
        try {
            render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            expect(screen.getByTestId('desktop-bot-android-frame').getAttribute('src')).toContain('aGVsbG8=');
            expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();

            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
            // The next capture is in flight. One poll is still a healthy screencap.
            expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();
            expect(vi.mocked(DesktopBotDesktopFrame)).toHaveBeenCalledTimes(2);

            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_SLOW_MS - 1); });
            expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();

            await act(async () => { await vi.advanceTimersByTimeAsync(1); });
            expect(screen.getByTestId('desktop-bot-android-stale').textContent).toContain('画面暂时刷新不了');
            expect(screen.getByTestId('desktop-bot-android-frame').getAttribute('src')).toContain('aGVsbG8=');

            await act(async () => {
                release(frame({ image_base64: 'bmV4dA==' }));
                await vi.advanceTimersByTimeAsync(0);
            });
            expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();
            expect(screen.getByTestId('desktop-bot-android-frame').getAttribute('src')).toContain('bmV4dA==');
        } finally {
            release(frame());
            vi.useRealTimers();
        }
    });

    it('marks the picture stale when the window returns after polling stopped', async () => {
        vi.useFakeTimers();
        const resolvers: Array<(value: FrameAwait) => void> = [];
        vi.mocked(DesktopBotDesktopFrame).mockImplementation(
            () => new Promise(resolve => { resolvers.push(resolve); }),
        );
        const hidden = vi.spyOn(Document.prototype, 'hidden', 'get').mockReturnValue(false);
        const settle = async (value: FrameAwait) => {
            const resolve = resolvers.shift();
            if (!resolve) throw new Error('no screencap waiting');
            await act(async () => {
                resolve(value);
                await vi.advanceTimersByTimeAsync(0);
            });
        };
        try {
            render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
            await settle(frame());
            expect(screen.getByTestId('desktop-bot-android-frame').getAttribute('src')).toContain('aGVsbG8=');
            expect(vi.mocked(DesktopBotDesktopFrame)).toHaveBeenCalledTimes(1);

            // The next poll confirms the same PNG. That confirmation, not the
            // first frame, is how fresh the still screen is.
            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
            await settle(frame());
            expect(vi.mocked(DesktopBotDesktopFrame)).toHaveBeenCalledTimes(2);
            expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();

            hidden.mockReturnValue(true);
            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_SLOW_MS - 1); });
            expect(vi.mocked(DesktopBotDesktopFrame)).toHaveBeenCalledTimes(2);
            expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();

            hidden.mockReturnValue(false);
            await act(async () => {
                document.dispatchEvent(new Event('visibilitychange'));
                await vi.advanceTimersByTimeAsync(0);
            });
            expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();
            expect(vi.mocked(DesktopBotDesktopFrame)).toHaveBeenCalledTimes(3);
            await settle(frame());

            hidden.mockReturnValue(true);
            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_SLOW_MS); });
            expect(vi.mocked(DesktopBotDesktopFrame)).toHaveBeenCalledTimes(3);
            expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();

            hidden.mockReturnValue(false);
            await act(async () => {
                document.dispatchEvent(new Event('visibilitychange'));
                await vi.advanceTimersByTimeAsync(0);
            });
            expect(screen.getByTestId('desktop-bot-android-stale').textContent).toContain('画面暂时刷新不了');
            expect(screen.getByTestId('desktop-bot-android-frame').getAttribute('src')).toContain('aGVsbG8=');
            expect(vi.mocked(DesktopBotDesktopFrame)).toHaveBeenCalledTimes(4);

            await settle(frame({ image_base64: 'bmV4dA==' }));
            expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();
            expect(screen.getByTestId('desktop-bot-android-frame').getAttribute('src')).toContain('bmV4dA==');
        } finally {
            hidden.mockRestore();
            for (const resolve of resolvers) resolve(frame());
            vi.useRealTimers();
        }
    });

    it('drops a screencap that finishes after the bot changed', async () => {
        vi.useFakeTimers({ toFake: ['setTimeout', 'setInterval', 'clearTimeout', 'clearInterval'] });
        let releaseOld: (value: FrameAwait) => void = () => {};
        let calls = 0;
        vi.mocked(DesktopBotDesktopFrame).mockImplementation((id: string) => {
            calls += 1;
            if (calls === 1) return Promise.resolve(frame({ image_base64: 'Zmlyc3Q=', device_name: '甲' }));
            if (id === 'bot_1') return new Promise(resolve => { releaseOld = resolve; });
            return Promise.resolve(frame({ image_base64: 'c2Vjb25k', device_name: '乙', width: 800, height: 1280 }));
        });
        try {
            const { rerender } = render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            expect(screen.getByTestId('desktop-bot-android-frame').getAttribute('src')).toContain('Zmlyc3Q=');
            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
            expect(calls).toBe(2);

            rerender(<DesktopBotAndroidScreen botId="bot_2" labels={labels} />);
            await act(async () => {
                releaseOld(frame({ image_base64: 'b2xkYm90', device_name: '旧', width: 100, height: 100 }));
                await vi.advanceTimersByTimeAsync(0);
            });
            const img = screen.getByTestId('desktop-bot-android-frame');
            expect(img.getAttribute('src') || '').not.toContain('b2xkYm90');
            expect(img.getAttribute('src')).toContain('c2Vjb25k');
            expect(screen.getByText('乙')).toBeTruthy();
            expect(screen.queryByText('旧')).toBeNull();
        } finally {
            releaseOld(frame());
            vi.useRealTimers();
        }
    });

    it('an asleep answer is not a picture', async () => {
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame({ desktop_state: 'asleep', image_base64: '' }));
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        await waitFor(() => expect(screen.getByTestId('desktop-bot-android-stale')).toBeTruthy());
        expect(screen.getByTestId('desktop-bot-android-stale').textContent).toContain('画面暂时刷新不了');
        expect(screen.queryByTestId('desktop-bot-android-frame')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-android-loading')).toBeNull();
        expect((screen.getByTestId('desktop-bot-android-take-control') as HTMLButtonElement).disabled).toBe(true);
    });

    it('screenshot-only iOS hides takeover and Android keys', () => {
        expect(IOS_SIM_FRAME_POLL_MS).toBeGreaterThanOrEqual(ANDROID_FRAME_POLL_MS);
        expect(IOS_SIM_FRAME_SLOW_MS).toBeGreaterThanOrEqual(12000);
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} inputEnabled={false} reason="Screenshot only; this simctl cannot inject gestures." pollMs={IOS_SIM_FRAME_POLL_MS} staleMs={IOS_SIM_FRAME_SLOW_MS} />);
        expect(screen.queryByTestId('desktop-bot-android-take-control')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-android-key-back')).toBeNull();
        expect(screen.queryByTestId('desktop-bot-android-key-home')).toBeNull();
        expect(screen.getByText('Screenshot only; this simctl cannot inject gestures.')).toBeTruthy();
    });

    it('sends the token of the picture it holds', async () => {
        vi.useFakeTimers();
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame({ frame_token: 'tok-1' }));
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        await act(async () => { await vi.advanceTimersByTimeAsync(0); });
        const calls = vi.mocked(DesktopBotDesktopFrame).mock.calls;
        expect(calls[0][0]).toBe('bot_1');
        expect(calls[0][1]).toBe('');
        await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS * 2); });
        const last = vi.mocked(DesktopBotDesktopFrame).mock.calls[vi.mocked(DesktopBotDesktopFrame).mock.calls.length - 1];
        expect(last[0]).toBe('bot_1');
        expect(last[1]).toBe('tok-1');
    });

    it('keeps the picture when the screen did not change', async () => {
        vi.useFakeTimers();
        vi.mocked(DesktopBotDesktopFrame)
            .mockResolvedValueOnce(frame({ frame_token: 'tok-1' }))
            .mockResolvedValue(frame({ image_base64: '', unchanged: true, frame_token: 'tok-1' }));
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        await act(async () => { await vi.advanceTimersByTimeAsync(0); });
        const img = screen.getByTestId('desktop-bot-android-frame') as HTMLImageElement;
        expect(img.src).toContain('aGVsbG8=');
        await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS * 2); });
        // The screen did not move: the picture stays and nothing is missing.
        expect((screen.getByTestId('desktop-bot-android-frame') as HTMLImageElement).src).toContain('aGVsbG8=');
        expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();
    });

    it('shows the stale chip when the device says the screen stopped refreshing', async () => {
        vi.useFakeTimers();
        vi.mocked(DesktopBotDesktopFrame)
            .mockResolvedValueOnce(frame({ frame_token: 'tok-1' }))
            .mockResolvedValue(frame({ frame_state: 'stale', frame_token: 'tok-1' }));
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        await act(async () => { await vi.advanceTimersByTimeAsync(0); });
        expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();
        await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS * 2); });
        expect(screen.getByTestId('desktop-bot-android-stale')).toBeTruthy();
    });

    it('keeps the picture fresh while the device says the screen is live', async () => {
        vi.useFakeTimers({ toFake: ['setTimeout', 'setInterval', 'clearTimeout', 'clearInterval'] });
        // The device is the authority about its own picture. A poll that
        // takes longer than the local budget is the phone refreshing, so
        // the chip must stay away even though the local clock ran out.
        let release: (value: FrameAwait) => void = () => undefined;
        vi.mocked(DesktopBotDesktopFrame)
            .mockResolvedValueOnce(frame({ frame_state: 'live', frame_token: 'tok-1' }))
            .mockImplementationOnce(() => new Promise(resolve => { release = resolve; }));
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        await act(async () => { await vi.advanceTimersByTimeAsync(0); });
        await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
        expect(vi.mocked(DesktopBotDesktopFrame)).toHaveBeenCalledTimes(2);
        await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_SLOW_MS * 2); });
        expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();
        release(frame({ image_base64: '', unchanged: true, frame_state: 'live', frame_token: 'tok-1' }));
        await act(async () => { await vi.advanceTimersByTimeAsync(0); });
        expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();
    });

    it('does not show the stale chip while a slow device is still answering', async () => {
        vi.useFakeTimers();
        // A screencap of a phone costs about half a second, so a read that
        // takes longer than the poll interval is the normal case. The
        // picture is old, not broken.
        expect(ANDROID_FRAME_SLOW_MS).toBeGreaterThan(1000);
        let release: (value: FrameAwait) => void = () => undefined;
        vi.mocked(DesktopBotDesktopFrame)
            .mockResolvedValueOnce(frame())
            .mockImplementationOnce(() => new Promise(resolve => { release = resolve; }));
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        await act(async () => { await vi.advanceTimersByTimeAsync(0); });
        expect(screen.getByTestId('desktop-bot-android-frame')).toBeTruthy();
        await act(async () => { await vi.advanceTimersByTimeAsync(1500); });
        expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();
        release(frame({ image_base64: 'bmV4dA==' }));
        await act(async () => { await vi.advanceTimersByTimeAsync(0); });
        expect(screen.queryByTestId('desktop-bot-android-stale')).toBeNull();
        expect((screen.getByTestId('desktop-bot-android-frame') as HTMLImageElement).src).toContain('bmV4dA==');
    });
});

// The H.264 stream carries the picture. The device must not be captured a
// second time: the stream already reads it, and two captures on one adb
// device split the picture.
describe('android screen with an H.264 stream', () => {
    it('shows the stream and stops polling the frame route', async () => {
        (DesktopBotDesktopFrame as unknown as ReturnType<typeof vi.fn>).mockClear();
        render(
            <DesktopBotAndroidScreen
                botId="bot_1"
                labels={labels}
                streamURL="https://hub.example/api/v1/desktop-handoff/0123456789abcdef/h264.html?view_only=1"
            />,
        );
        await waitFor(() => { expect(screen.getByTestId('desktop-bot-android-stream')).toBeTruthy(); });
        expect(screen.queryByTestId('desktop-bot-android-frame')).toBeNull();
        expect(DesktopBotDesktopFrame).not.toHaveBeenCalled();
    });

    it('binds a non-passive wheel listener on the picture so the panel does not scroll', async () => {
        const added: Array<{ type: string; options?: unknown }> = [];
        const realAdd = EventTarget.prototype.addEventListener;
        const addSpy = vi.spyOn(EventTarget.prototype, 'addEventListener').mockImplementation(function (this: EventTarget, type: string, listener: EventListenerOrEventListenerObject | null, options?: boolean | AddEventListenerOptions) {
            if (type === 'wheel') added.push({ type, options });
            return realAdd.call(this, type, listener, options);
        });
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        try {
            const view = render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
            const img = await screen.findByTestId('desktop-bot-android-frame');
            // Watch mode is a picture. A wheel there still belongs to the panel.
            img.dispatchEvent(new WheelEvent('wheel', { deltaY: 120, cancelable: true, bubbles: true }));
            expect(added.some(entry => entry.options && typeof entry.options === 'object' && (entry.options as AddEventListenerOptions).passive === false)).toBe(false);

            fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
            const bound = added.find(entry => entry.options && typeof entry.options === 'object' && (entry.options as AddEventListenerOptions).passive === false);
            expect(bound).toBeTruthy();
            const wheel = new WheelEvent('wheel', { deltaY: 120, cancelable: true, bubbles: true });
            img.dispatchEvent(wheel);
            expect(wheel.defaultPrevented).toBe(true);
            // Control is required before a wheel is cancelled or injected.
            expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();

            // Giving control back drops the listener, so a later wheel scrolls again.
            const removed: string[] = [];
            const realRemove = EventTarget.prototype.removeEventListener;
            const removeSpy = vi.spyOn(EventTarget.prototype, 'removeEventListener').mockImplementation(function (this: EventTarget, type: string, listener: EventListenerOrEventListenerObject | null, options?: boolean | EventListenerOptions) {
                if (type === 'wheel') removed.push(type);
                return realRemove.call(this, type, listener, options);
            });
            try {
                fireEvent.click(screen.getByTestId('desktop-bot-android-watch-only'));
            } finally {
                removeSpy.mockRestore();
            }
            expect(removed).toContain('wheel');
            view.unmount();
        } finally {
            addSpy.mockRestore();
        }
    });

    it('leaves a wheel alone and sends nothing until control is taken', async () => {
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        const view = render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        const img = await screen.findByTestId('desktop-bot-android-frame');
        const watching = new WheelEvent('wheel', { deltaY: 80, cancelable: true, bubbles: true });
        img.dispatchEvent(watching);
        expect(watching.defaultPrevented).toBe(false);
        expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();

        fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
        const held = new WheelEvent('wheel', { deltaY: 80, cancelable: true, bubbles: true });
        img.dispatchEvent(held);
        expect(held.defaultPrevented).toBe(true);

        fireEvent.click(screen.getByTestId('desktop-bot-android-watch-only'));
        const released = new WheelEvent('wheel', { deltaY: 80, cancelable: true, bubbles: true });
        img.dispatchEvent(released);
        expect(released.defaultPrevented).toBe(false);
        expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();
        view.unmount();

        const streamed = render(
            <DesktopBotAndroidScreen
                botId="bot_1"
                labels={labels}
                streamURL="https://hub.example/api/v1/desktop-handoff/0123456789abcdef/h264.html?view_only=1"
            />,
        );
        const box = await screen.findByTestId('desktop-bot-android-stream');
        const streamWheel = new WheelEvent('wheel', { deltaY: -40, cancelable: true, bubbles: true });
        box.dispatchEvent(streamWheel);
        expect(streamWheel.defaultPrevented).toBe(false);
        expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();
        streamed.unmount();
    });

    it('binds the same non-passive wheel listener on the stream box', async () => {
        const added: Array<{ type: string; options?: unknown }> = [];
        const realAdd = EventTarget.prototype.addEventListener;
        const addSpy = vi.spyOn(EventTarget.prototype, 'addEventListener').mockImplementation(function (this: EventTarget, type: string, listener: EventListenerOrEventListenerObject | null, options?: boolean | AddEventListenerOptions) {
            if (type === 'wheel') added.push({ type, options });
            return realAdd.call(this, type, listener, options);
        });
        try {
            render(
                <DesktopBotAndroidScreen
                    botId="bot_1"
                    labels={labels}
                    streamURL="https://hub.example/api/v1/desktop-handoff/0123456789abcdef/h264.html?view_only=1"
                />,
            );
            const box = await screen.findByTestId('desktop-bot-android-stream');
            fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
            expect(added.some(entry => entry.options && typeof entry.options === 'object' && (entry.options as AddEventListenerOptions).passive === false)).toBe(true);
            const wheel = new WheelEvent('wheel', { deltaY: -40, cancelable: true, bubbles: true });
            box.dispatchEvent(wheel);
            expect(wheel.defaultPrevented).toBe(true);
            expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();
            // Controlling must not rewrite the stream to view_only=0. That
            // flag is what DesktopBotH264Player reads as wantInput; opening
            // it would also send desktop pointer/wheel events into the
            // phone stream, on top of the swipe this screen already injects.
            expect(screen.getByTestId('desktop-bot-h264-player').getAttribute('data-stream-url')).toBe(
                'https://hub.example/api/v1/desktop-handoff/0123456789abcdef/h264.html?view_only=1',
            );
        } finally {
            addSpy.mockRestore();
        }
    });

it('maps a wheel onto device pixels, clamping the bars and falling back to the picture center', async () => {
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        // Same letterbox as the tap test: 600×500 showing 1080×2400,
        // height-limited (scale 0.2083, drawn 225×500, left margin 187.5).
        // Take control first. The wheel listener is attached then, and a
        // later spy on the live node is the rect that listener measures.
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        const img = await screen.findByTestId('desktop-bot-android-frame');
        const screenEl = screen.getByTestId('desktop-bot-android-screen');
        fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
        const rectSpy = vi.spyOn(img, 'getBoundingClientRect').mockReturnValue({
            width: 600, height: 500, left: 0, top: 0, right: 600, bottom: 500, x: 0, y: 0, toJSON: () => ({}),
        } as DOMRect);
        try {
            // Inside the bitmap: client (400, 125) on a 600×500 box showing
            // 1080×2400. Height limits the scale to 500/2400, the drawn
            // width is 225, and the left bar is 187.5. devicePoint floors
            // (400-187.5)/(500/2400) = 1020, and 125/(500/2400) = 600.
            await act(async () => {
                img.dispatchEvent(new WheelEvent('wheel', { clientX: 400, clientY: 125, deltaY: 120, cancelable: true, bubbles: true }));
            });
            expect(screenEl.getAttribute('data-wheel-x')).toBe('1020');
            expect(screenEl.getAttribute('data-wheel-y')).toBe('600');

            // A notch on the left black bar clamps to the bitmap edge
            // instead of being dropped. clientX 0 is left of the 187.5 margin.
            await act(async () => {
                img.dispatchEvent(new WheelEvent('wheel', { clientX: 0, clientY: 125, deltaY: 120, cancelable: true, bubbles: true }));
            });
            expect(screenEl.getAttribute('data-wheel-x')).toBe('0');
            expect(screenEl.getAttribute('data-wheel-y')).toBe('600');

            // No drawable rect means the letterbox cannot be computed. The
            // point falls back to the middle of the 1080×2400 picture.
            rectSpy.mockReturnValue({
                width: 0, height: 0, left: 0, top: 0, right: 0, bottom: 0, x: 0, y: 0, toJSON: () => ({}),
            } as DOMRect);
            await act(async () => {
                img.dispatchEvent(new WheelEvent('wheel', { clientX: 400, clientY: 125, deltaY: 120, cancelable: true, bubbles: true }));
            });
            expect(screenEl.getAttribute('data-wheel-x')).toBe('540');
            expect(screenEl.getAttribute('data-wheel-y')).toBe('1200');

            // Mapping is not an injection. The gesture is a later step.
            expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();
        } finally {
            rectSpy.mockRestore();
        }
    });

    it('falls back to the frame route when the stream gives up', async () => {
        vi.useFakeTimers();
        (DesktopBotDesktopFrame as unknown as ReturnType<typeof vi.fn>).mockClear();
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        render(
            <DesktopBotAndroidScreen
                botId="bot_1"
                labels={labels}
                streamURL="https://hub.example/api/v1/desktop-handoff/0123456789abcdef/h264.html?view_only=1"
            />,
        );
        await act(async () => { await vi.advanceTimersByTimeAsync(0); });
        expect(screen.getByTestId('desktop-bot-h264-player')).toBeTruthy();
        // The stream is up, so the device is not captured a second time.
        expect(DesktopBotDesktopFrame).not.toHaveBeenCalled();
        // The stream reports that it stays silent: the frame route takes
        // the picture over.
        await act(async () => { fireEvent.click(screen.getByTestId('desktop-bot-h264-player')); });
        await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
        expect(screen.getByTestId('desktop-bot-android-frame')).toBeTruthy();
        expect(DesktopBotDesktopFrame).toHaveBeenCalled();
    });

    it('converts wheel deltaMode to pixels before a swipe is measured', () => {
        expect(ANDROID_WHEEL_FLUSH_MS).toBeGreaterThanOrEqual(60);
        expect(ANDROID_WHEEL_FLUSH_MS).toBeLessThanOrEqual(100);
        // Pixels pass through. Lines are the CSS line (16px). A page is one
        // viewport of the picture, so a page-mode notch crosses the screen.
        expect(wheelDeltaPixels(0, 120, WheelEvent.DOM_DELTA_PIXEL)).toEqual({ dx: 0, dy: 120 });
        expect(wheelDeltaPixels(2, -3, WheelEvent.DOM_DELTA_LINE)).toEqual({ dx: 32, dy: -48 });
        expect(wheelDeltaPixels(0, 1, WheelEvent.DOM_DELTA_PAGE, { w: 1080, h: 2400 })).toEqual({ dx: 0, dy: 2400 });
        expect(wheelDeltaPixels(-1, 0, WheelEvent.DOM_DELTA_PAGE, { w: 1080, h: 2400 })).toEqual({ dx: -1080, dy: 0 });
        // An unknown mode still moves the picture, as pixels.
        expect(wheelDeltaPixels(0, 40, 9)).toEqual({ dx: 0, dy: 40 });
        // CSS pixels already. A 2x display is not scaled again here.
        expect(wheelDeltaPixels(0, 16, WheelEvent.DOM_DELTA_PIXEL, { w: 2, h: 2 })).toEqual({ dx: 0, dy: 16 });
        // NaN, Infinity, and a stuck huge delta are not travel, and they do
        // not come back as Infinity for the burst accumulator to keep.
        expect(wheelDeltaPixels(Number.NaN, 10, WheelEvent.DOM_DELTA_PIXEL)).toEqual({ dx: 0, dy: 0 });
        expect(wheelDeltaPixels(1, Number.POSITIVE_INFINITY, WheelEvent.DOM_DELTA_LINE)).toEqual({ dx: 0, dy: 0 });
        const capped = wheelDeltaPixels(0, 1e16, WheelEvent.DOM_DELTA_PIXEL);
        expect(capped.dy).toBe(100_000);
        expect(Number.isFinite(capped.dy)).toBe(true);
        expect(wheelDeltaPixels(0, 1, WheelEvent.DOM_DELTA_PAGE, { w: Number.NaN, h: 0 })).toEqual({ dx: 0, dy: 320 });
    });

    it('folds wheel travel into one short swipe opposite the notch', () => {
        // A downward notch (positive deltaY) moves the finger up, so the
        // content moves up and reveals what is below. 120px * 1.5 = 180 device pixels.
        const down = wheelSwipeGesture({ x: 540, y: 1200 }, 0, 120, { w: 1080, h: 2400 });
        expect(down).toEqual({ x1: 540, y1: 1200, x2: 540, y2: 1020, duration_ms: 80 });
        // Horizontal travel follows the same opposition.
        const right = wheelSwipeGesture({ x: 540, y: 1200 }, 40, 0, { w: 1080, h: 2400 });
        expect(right).toEqual({ x1: 540, y1: 1200, x2: 480, y2: 1200, duration_ms: 80 });
        // A page-mode burst is capped to 60% of the picture, not flung off it.
        const page = wheelSwipeGesture({ x: 100, y: 100 }, 0, 2400, { w: 1080, h: 2400 });
        expect(page?.y2).toBe(0);
        expect(page?.y1).toBe(100);
        // Below one device pixel is not a gesture, and a missing size is not one either.
        expect(wheelSwipeGesture({ x: 10, y: 10 }, 0, 0.2, { w: 1080, h: 2400 })).toBeNull();
        expect(wheelSwipeGesture({ x: 10, y: 10 }, 0, 120, { w: 0, h: 0 })).toBeNull();
    });

    it('coalesces a wheel burst into one swipe after the flush window', async () => {
        vi.useFakeTimers();
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        await act(async () => { await vi.advanceTimersByTimeAsync(0); });
        const img = screen.getByTestId('desktop-bot-android-frame');
        fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
        const rectSpy = vi.spyOn(img, 'getBoundingClientRect').mockReturnValue({
            width: 600, height: 500, left: 0, top: 0, right: 600, bottom: 500, x: 0, y: 0, toJSON: () => ({}),
        } as DOMRect);
        try {
            // Three notches inside the window are one swipe, not three.
            // deltaMode is pixels here. 40+40+40 = 120, finger travels 180 up.
            await act(async () => {
                img.dispatchEvent(new WheelEvent('wheel', { clientX: 400, clientY: 125, deltaY: 40, deltaMode: WheelEvent.DOM_DELTA_PIXEL, cancelable: true, bubbles: true }));
                img.dispatchEvent(new WheelEvent('wheel', { clientX: 400, clientY: 125, deltaY: 40, deltaMode: WheelEvent.DOM_DELTA_PIXEL, cancelable: true, bubbles: true }));
                img.dispatchEvent(new WheelEvent('wheel', { clientX: 400, clientY: 125, deltaY: 40, deltaMode: WheelEvent.DOM_DELTA_PIXEL, cancelable: true, bubbles: true }));
            });
            expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();
            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_WHEEL_FLUSH_MS - 1); });
            expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();
            await act(async () => { await vi.advanceTimersByTimeAsync(1); });
            expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledTimes(1);
            expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledWith('bot_1', {
                action: 'swipe', x1: 1020, y1: 600, x2: 1020, y2: 420, duration_ms: 80,
            });

            // A line-mode notch is scaled before it is accumulated. 3 lines
            // are 48px, and the finger travels 72 device pixels up from the
            // same mapped point.
            vi.mocked(DesktopBotAndroidInput).mockClear();
            await act(async () => {
                img.dispatchEvent(new WheelEvent('wheel', { clientX: 400, clientY: 125, deltaY: 3, deltaMode: WheelEvent.DOM_DELTA_LINE, cancelable: true, bubbles: true }));
            });
            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_WHEEL_FLUSH_MS); });
            expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledTimes(1);
            expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledWith('bot_1', {
                action: 'swipe', x1: 1020, y1: 600, x2: 1020, y2: 528, duration_ms: 80,
            });

            // A page-mode notch uses the device viewport (2400), then the
            // travel cap (60% = 1440) clamps the finger to the bitmap edge.
            vi.mocked(DesktopBotAndroidInput).mockClear();
            await act(async () => {
                img.dispatchEvent(new WheelEvent('wheel', { clientX: 400, clientY: 125, deltaY: 1, deltaMode: WheelEvent.DOM_DELTA_PAGE, cancelable: true, bubbles: true }));
            });
            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_WHEEL_FLUSH_MS); });
            expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledWith('bot_1', {
                action: 'swipe', x1: 1020, y1: 600, x2: 1020, y2: 0, duration_ms: 80,
            });

            // A burst of capped notches must not overflow the accumulator.
            // Without the window cap the sum becomes Infinity and the flush
            // throws the gesture away, so the next ordinary notch is lost too.
            vi.mocked(DesktopBotAndroidInput).mockClear();
            await act(async () => {
                for (let i = 0; i < 20; i++) {
                    img.dispatchEvent(new WheelEvent('wheel', { clientX: 400, clientY: 125, deltaY: 1e8, deltaMode: WheelEvent.DOM_DELTA_PIXEL, cancelable: true, bubbles: true }));
                }
            });
            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_WHEEL_FLUSH_MS); });
            expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledTimes(1);
            expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledWith('bot_1', {
                action: 'swipe', x1: 1020, y1: 600, x2: 1020, y2: 0, duration_ms: 80,
            });

            // Dropping control before the window ends drops the burst. It
            // must not inject a swipe into a picture we no longer hold.
            vi.mocked(DesktopBotAndroidInput).mockClear();
            await act(async () => {
                img.dispatchEvent(new WheelEvent('wheel', { clientX: 400, clientY: 125, deltaY: 80, cancelable: true, bubbles: true }));
            });
            fireEvent.click(screen.getByTestId('desktop-bot-android-watch-only'));
            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_WHEEL_FLUSH_MS); });
            expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();
        } finally {
            rectSpy.mockRestore();
        }
    });

    it('does not inject a queued wheel swipe after control is given back', async () => {
        let releaseTap: () => void = () => undefined;
        vi.mocked(DesktopBotAndroidInput).mockImplementation(() => new Promise(resolve => {
            releaseTap = () => resolve({ ok: true });
        }));
        vi.useFakeTimers();
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        try {
            render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            const img = screen.getByTestId('desktop-bot-android-frame');
            fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
            const rectSpy = vi.spyOn(img, 'getBoundingClientRect').mockReturnValue({
                width: 600, height: 500, left: 0, top: 0, right: 600, bottom: 500, x: 0, y: 0, toJSON: () => ({}),
            } as DOMRect);
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 400, clientY: 125 });
            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 400, clientY: 125 });
            expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledTimes(1);

            await act(async () => {
                img.dispatchEvent(new WheelEvent('wheel', { clientX: 400, clientY: 125, deltaY: 80, deltaMode: WheelEvent.DOM_DELTA_PIXEL, cancelable: true, bubbles: true }));
            });
            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_WHEEL_FLUSH_MS); });
            fireEvent.click(screen.getByTestId('desktop-bot-android-watch-only'));
            await act(async () => { releaseTap(); await Promise.resolve(); });
            expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledTimes(1);
            rectSpy.mockRestore();
        } finally {
            vi.mocked(DesktopBotAndroidInput).mockResolvedValue({ ok: true });
            vi.useRealTimers();
        }
    });

    it('drops a wheel burst when the picture falls back from H.264 to JPEG', async () => {
        vi.useFakeTimers();
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        const streamURL = 'https://hub.example/api/v1/desktop-handoff/0123456789abcdef/h264.html?view_only=1';
        try {
            const view = render(
                <DesktopBotAndroidScreen botId="bot_1" labels={labels} streamURL={streamURL} />,
            );
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            const box = screen.getByTestId('desktop-bot-android-stream');
            fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
            const rectSpy = vi.spyOn(box, 'getBoundingClientRect').mockReturnValue({
                width: 600, height: 500, left: 0, top: 0, right: 600, bottom: 500, x: 0, y: 0, toJSON: () => ({}),
            } as DOMRect);
            await act(async () => {
                box.dispatchEvent(new WheelEvent('wheel', { clientX: 400, clientY: 125, deltaY: 80, deltaMode: WheelEvent.DOM_DELTA_PIXEL, cancelable: true, bubbles: true }));
            });
            // The stream gave up. The JPEG that replaces it is a different
            // picture: the burst counted on the stream box must not flush
            // onto the phone after the switch.
            fireEvent.click(screen.getByTestId('desktop-bot-h264-player'));
            view.rerender(<DesktopBotAndroidScreen botId="bot_1" labels={labels} streamURL="" />);
            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_WHEEL_FLUSH_MS); });
            expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();
            // The JPEG poll is slower than the flush. Advance it so the
            // assertion is that the new picture is up and still idle.
            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS); });
            expect(screen.getByTestId('desktop-bot-android-frame')).toBeTruthy();
            expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();
            rectSpy.mockRestore();
        } finally {
            vi.useRealTimers();
        }
    });

    it('drops a wheel burst when the stream socket dies before the flush', async () => {
        vi.useFakeTimers();
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        try {
            render(
                <DesktopBotAndroidScreen
                    botId="bot_1"
                    labels={labels}
                    streamURL="https://hub.example/api/v1/desktop-handoff/0123456789abcdef/h264.html?view_only=1"
                />,
            );
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            const box = screen.getByTestId('desktop-bot-android-stream');
            fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
            const rectSpy = vi.spyOn(box, 'getBoundingClientRect').mockReturnValue({
                width: 600, height: 500, left: 0, top: 0, right: 600, bottom: 500, x: 0, y: 0, toJSON: () => ({}),
            } as DOMRect);
            await act(async () => {
                box.dispatchEvent(new WheelEvent('wheel', { clientX: 400, clientY: 125, deltaY: 80, deltaMode: WheelEvent.DOM_DELTA_PIXEL, cancelable: true, bubbles: true }));
            });
            fireEvent.click(screen.getByTestId('desktop-bot-h264-disconnect'));
            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_WHEEL_FLUSH_MS); });
            expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();
            // The box is still in the tree until JPEG arrives, but it is no
            // longer the picture. A wheel on it must not start another burst.
            const late = new WheelEvent('wheel', { clientX: 400, clientY: 125, deltaY: 80, deltaMode: WheelEvent.DOM_DELTA_PIXEL, cancelable: true, bubbles: true });
            box.dispatchEvent(late);
            expect(late.defaultPrevented).toBe(false);
            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_WHEEL_FLUSH_MS); });
            expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();
            rectSpy.mockRestore();
        } finally {
            vi.useRealTimers();
        }
    });

    it('takes the wheel listener off the old picture when the bot changes', async () => {
        vi.useFakeTimers();
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        try {
            const view = render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            const img = screen.getByTestId('desktop-bot-android-frame');
            fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
            const rectSpy = vi.spyOn(img, 'getBoundingClientRect').mockReturnValue({
                width: 600, height: 500, left: 0, top: 0, right: 600, bottom: 500, x: 0, y: 0, toJSON: () => ({}),
            } as DOMRect);
            view.rerender(<DesktopBotAndroidScreen botId="bot_2" labels={labels} />);
            // The effect that unbinds runs after paint. This wheel is on the
            // picture still showing, and it belongs to the phone just left.
            const late = new WheelEvent('wheel', { clientX: 400, clientY: 125, deltaY: 80, deltaMode: WheelEvent.DOM_DELTA_PIXEL, cancelable: true, bubbles: true });
            img.dispatchEvent(late);
            expect(late.defaultPrevented).toBe(false);
            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_WHEEL_FLUSH_MS); });
            expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();
            rectSpy.mockRestore();
        } finally {
            vi.useRealTimers();
        }
    });

    it('does not inject a swipe already in flight when the picture unmounts', async () => {
        let releaseTap: () => void = () => undefined;
        vi.mocked(DesktopBotAndroidInput).mockImplementation(() => new Promise(resolve => {
            releaseTap = () => resolve({ ok: true });
        }));
        vi.useFakeTimers();
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        try {
            const view = render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            const img = screen.getByTestId('desktop-bot-android-frame');
            fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
            const rectSpy = vi.spyOn(img, 'getBoundingClientRect').mockReturnValue({
                width: 600, height: 500, left: 0, top: 0, right: 600, bottom: 500, x: 0, y: 0, toJSON: () => ({}),
            } as DOMRect);
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 400, clientY: 125 });
            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 400, clientY: 125 });
            expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledTimes(1);

            await act(async () => {
                img.dispatchEvent(new WheelEvent('wheel', { clientX: 400, clientY: 125, deltaY: 80, deltaMode: WheelEvent.DOM_DELTA_PIXEL, cancelable: true, bubbles: true }));
            });
            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_WHEEL_FLUSH_MS); });
            view.unmount();
            await act(async () => { releaseTap(); await Promise.resolve(); });
            expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledTimes(1);
            rectSpy.mockRestore();
        } finally {
            vi.mocked(DesktopBotAndroidInput).mockResolvedValue({ ok: true });
            vi.useRealTimers();
        }
    });

    it('does not inject a queued wheel swipe when injection is turned off', async () => {
        let releaseTap: () => void = () => undefined;
        vi.mocked(DesktopBotAndroidInput).mockImplementation(() => new Promise(resolve => {
            releaseTap = () => resolve({ ok: true });
        }));
        vi.useFakeTimers();
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame());
        try {
            const view = render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
            await act(async () => { await vi.advanceTimersByTimeAsync(0); });
            const img = screen.getByTestId('desktop-bot-android-frame');
            fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
            const rectSpy = vi.spyOn(img, 'getBoundingClientRect').mockReturnValue({
                width: 600, height: 500, left: 0, top: 0, right: 600, bottom: 500, x: 0, y: 0, toJSON: () => ({}),
            } as DOMRect);
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 400, clientY: 125 });
            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 1, button: 0, clientX: 400, clientY: 125 });
            expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledTimes(1);

            await act(async () => {
                img.dispatchEvent(new WheelEvent('wheel', { clientX: 400, clientY: 125, deltaY: 80, deltaMode: WheelEvent.DOM_DELTA_PIXEL, cancelable: true, bubbles: true }));
            });
            await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_WHEEL_FLUSH_MS); });
            view.rerender(<DesktopBotAndroidScreen botId="bot_1" labels={labels} inputEnabled={false} />);
            await act(async () => { releaseTap(); await Promise.resolve(); });
            expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledTimes(1);
            rectSpy.mockRestore();
        } finally {
            vi.mocked(DesktopBotAndroidInput).mockResolvedValue({ ok: true });
            vi.useRealTimers();
        }
    });
});

