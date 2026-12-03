import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { ANDROID_FRAME_MISS_BEFORE_STALE, ANDROID_FRAME_POLL_MS, DesktopBotAndroidScreen } from './DesktopBotAndroidScreen';
import { DesktopBotAndroidInput, DesktopBotDesktopFrame } from '../../../wailsjs/go/main/App';

vi.mock('../../../wailsjs/go/main/App', () => ({
    DesktopBotDesktopFrame: vi.fn(),
    DesktopBotAndroidInput: vi.fn(async () => ({ ok: true })),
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
            // Watch-only by default: a press sends nothing.
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, clientX: 50, clientY: 50 });
            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 1, clientX: 52, clientY: 52 });
            expect(vi.mocked(DesktopBotAndroidInput)).not.toHaveBeenCalled();
            // Take control, then tap near the top-left. Half scale doubles
            // every client pixel onto the device frame.
            fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, clientX: 10, clientY: 20 });
            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 1, clientX: 12, clientY: 22 });
            await waitFor(() => expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledTimes(1));
            // The tap lands where the finger lifted.
            expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledWith('bot_1', { action: 'tap', x: 24, y: 44 });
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
        const rectSpy = vi.spyOn(HTMLImageElement.prototype, 'getBoundingClientRect').mockReturnValue({
            width: 600, height: 500, left: 0, top: 0, right: 600, bottom: 500, x: 0, y: 0, toJSON: () => ({}),
        } as DOMRect);
        try {
            render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
            const img = await screen.findByTestId('desktop-bot-android-frame');
            fireEvent.click(screen.getByTestId('desktop-bot-android-take-control'));
            fireEvent.pointerDown(img, { isPrimary: true, pointerId: 1, clientX: 400, clientY: 125 });
            fireEvent.pointerUp(img, { isPrimary: true, pointerId: 1, clientX: 402, clientY: 127 });
            await waitFor(() => expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledTimes(1));
            expect(vi.mocked(DesktopBotAndroidInput)).toHaveBeenCalledWith('bot_1', { action: 'tap', x: 1029, y: 609 });
        } finally {
            rectSpy.mockRestore();
        }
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

    it('an asleep answer is not a picture', async () => {
        vi.mocked(DesktopBotDesktopFrame).mockResolvedValue(frame({ desktop_state: 'asleep', image_base64: '' }));
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        await waitFor(() => expect(screen.getByTestId('desktop-bot-android-stale')).toBeTruthy());
        expect(screen.queryByTestId('desktop-bot-android-frame')).toBeNull();
    });
});
