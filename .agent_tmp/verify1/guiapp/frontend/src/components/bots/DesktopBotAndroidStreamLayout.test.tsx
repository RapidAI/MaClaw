import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { useEffect, useRef } from 'react';
import { ANDROID_FRAME_POLL_MS, DesktopBotAndroidScreen } from './DesktopBotAndroidScreen';
import { DesktopBotDesktopFrame } from '../../../wailsjs/go/main/App';

vi.mock('../../../wailsjs/go/main/App', () => ({
    DesktopBotDesktopFrame: vi.fn(async () => ({ desktop_state: 'running' })),
    DesktopBotAndroidInput: vi.fn(async () => ({ ok: true })),
    LogFrontendDiagnostic: vi.fn(async () => undefined),
}));

// The player mock answers the way the real one does: the hello carries the
// device size, and a frame is what says the picture moved. The extra
// buttons stand for the channel dying, for the next attempt and for a
// picture reaching the screen.
vi.mock('./DesktopBotH264Player', () => ({
    DesktopBotH264Player: ({
        onHello,
        onFrame,
        onDisconnect,
    }: {
        onHello?: (info: { deviceWidth?: number; deviceHeight?: number; deviceName?: string }) => void;
        onFrame?: () => void;
        onDisconnect?: () => void;
    }) => {
        // The real player says hello once per connection, not once per
        // render: the callback identity changes with every parent render.
        const helloRef = useRef(onHello);
        helloRef.current = onHello;
        const frameRef = useRef(onFrame);
        frameRef.current = onFrame;
        useEffect(() => {
            helloRef.current?.({ deviceWidth: 1920, deviceHeight: 1200, deviceName: 'Android 平板' });
        }, []);
        return (
            <>
                <button type="button" data-testid="h264-disconnect" onClick={() => onDisconnect?.()} />
                <button type="button" data-testid="h264-frame" onClick={() => frameRef.current?.()} />
                <button
                    type="button"
                    data-testid="h264-hello"
                    onClick={() => helloRef.current?.({ deviceWidth: 1920, deviceHeight: 1200, deviceName: 'Android 平板' })}
                />
            </>
        );
    },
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

const streamURL = 'http://hub.example/api/v1/desktop-handoff/abc/h264.html?view_only=1';

function workspaceCSS(): string {
    const fromFrontend = join(process.cwd(), 'src/components/bots/DesktopBotWorkspace.css');
    const cssPath = existsSync(fromFrontend)
        ? fromFrontend
        : join(process.cwd(), 'guiapp/frontend/src/components/bots/DesktopBotWorkspace.css');
    return readFileSync(cssPath, 'utf8');
}

const takeover = () => screen.getByTestId('desktop-bot-android-take-control') as HTMLButtonElement;
const picture = () => screen.getByTestId('desktop-bot-android-screen') as HTMLElement;
const pictureBox = () => picture().querySelector('.desktop-bot-android__picture')?.className || '';

beforeEach(() => {
    vi.mocked(DesktopBotDesktopFrame).mockReset();
    vi.mocked(DesktopBotDesktopFrame).mockResolvedValue({ desktop_state: 'running' });
});

afterEach(() => {
    vi.useRealTimers();
});

// The H.264 lane lost its picture to a 0x0 box: the stream box is
// absolutely positioned all the way down, so a percentage width resolved
// against an indefinite (shrink-to-fit) parent and the whole picture
// collapsed. The stream ran fine; there was simply nowhere to draw it.
describe('the tablet (H.264) stream box stays measurable', () => {
    it('gives the stream box a definite width instead of a percentage', () => {
        const css = workspaceCSS();
        const rule = css.match(/(?:^|\n)\.desktop-bot-android__stream\s*\{([^}]*)\}/);
        expect(rule).toBeTruthy();
        const body = rule ? rule[1] : '';
        expect(body).toMatch(/width:\s*min\(70vw,\s*460px\)/);
        // A percentage width here is the collapse: nothing inside the box is
        // in flow, so there is nothing to measure it against.
        expect(body).not.toMatch(/(?:^|[\s;{])width:\s*100%/);
        expect(body).toMatch(/max-width:\s*100%/);
    });

    it('lets the expanded layer fill the stage with the box', () => {
        const css = workspaceCSS();
        const expanded = css.match(/\.desktop-bot-android\.is-expanded \.desktop-bot-android__stream\s*\{([^}]*)\}/);
        expect(expanded).toBeTruthy();
        const body = expanded ? expanded[1] : '';
        expect(body).toMatch(/position:\s*absolute/);
        expect(body).toMatch(/inset:\s*0/);
    });

    it('renders the device facts as plain text, not pills like the mode buttons', async () => {
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} streamURL={streamURL} />);
        await waitFor(() => expect(screen.getByText('1920×1200')).toBeTruthy());
        const resolution = screen.getByText('1920×1200');
        expect(resolution.className).toContain('desktop-bot-android__fact');
        expect(resolution.className).not.toContain('desktop-bot-android__chip');
        const device = screen.getByText('Android 平板');
        expect(device.className).toContain('desktop-bot-android__fact');
        expect(device.className).not.toContain('desktop-bot-android__chip');
    });

    it('keeps the pill styling on the alarm chips only', () => {
        const css = workspaceCSS();
        const fact = css.match(/\.desktop-bot-android__fact\s*\{([^}]*)\}/);
        expect(fact).toBeTruthy();
        const body = fact ? fact[1] : '';
        // No wash, no border, no radius: the facts must not borrow any of
        // the button affordances the mode buttons above them carry.
        expect(body).not.toMatch(/background/);
        expect(body).not.toMatch(/border/);
    });

    it('keeps the device aspect on the box, and drops it in the expanded layer', async () => {
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} streamURL={streamURL} />);
        await waitFor(() => expect(screen.getByText('1920×1200')).toBeTruthy());
        const box = screen.getByTestId('desktop-bot-android-stream') as HTMLElement;
        expect(box.style.aspectRatio).toBe('1920 / 1200');
        expect(picture().className).not.toContain('is-expanded');

        fireEvent.click(screen.getByTestId('desktop-bot-android-expand'));
        await waitFor(() => expect(picture().className).toContain('is-expanded'));
        const expandedBox = screen.getByTestId('desktop-bot-android-stream') as HTMLElement;
        // The expanded stage letterboxes the picture in the canvas itself, so
        // an aspect ratio here would make the box taller than the stage.
        expect(expandedBox.style.aspectRatio).toBe('');
    });
});

// The stream and the polled frame route are two answers to the same
// question. The stale flag belongs to whichever one is carrying the picture:
// a flag left over from the frame route kept the takeover button disabled
// over a picture that was moving.
describe('the tablet takeover follows the picture that is on screen', () => {
    it('keeps the takeover usable while the stream carries the picture', async () => {
        vi.mocked(DesktopBotDesktopFrame).mockRejectedValue(new Error('down'));
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} streamURL={streamURL} />);
        await waitFor(() => expect(screen.getByText('1920×1200')).toBeTruthy());
        fireEvent.click(screen.getByTestId('h264-frame'));
        await act(async () => { await new Promise(resolve => setTimeout(resolve, ANDROID_FRAME_POLL_MS * 3)); });
        expect(takeover().disabled).toBe(false);
        expect(pictureBox()).not.toContain('is-stale');
    });

    it('marks the picture stale when the stream dies, and live again on the next frame', async () => {
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} streamURL={streamURL} />);
        await waitFor(() => expect(screen.getByText('1920×1200')).toBeTruthy());
        fireEvent.click(screen.getByTestId('h264-frame'));
        expect(takeover().disabled).toBe(false);

        fireEvent.click(screen.getByTestId('h264-disconnect'));
        await waitFor(() => expect(takeover().disabled).toBe(true));
        expect(pictureBox()).toContain('is-stale');

        fireEvent.click(screen.getByTestId('h264-frame'));
        await waitFor(() => expect(takeover().disabled).toBe(false));
        expect(pictureBox()).not.toContain('is-stale');
    });

    it('leaves the empty state clean when the channel dies before any picture', async () => {
        render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} streamURL={streamURL} />);
        await waitFor(() => expect(screen.getByText('1920×1200')).toBeTruthy());
        fireEvent.click(screen.getByTestId('h264-disconnect'));
        await waitFor(() => expect(pictureBox()).not.toContain('is-stale'));
    });

    it('lets the stream take over a picture the frame route had already called stale', async () => {
        vi.useFakeTimers();
        vi.mocked(DesktopBotDesktopFrame).mockRejectedValue(new Error('down'));
        const { rerender } = render(<DesktopBotAndroidScreen botId="bot_1" labels={labels} />);
        await act(async () => { await vi.advanceTimersByTimeAsync(ANDROID_FRAME_POLL_MS * 4); });
        expect(takeover().disabled).toBe(true);

        rerender(<DesktopBotAndroidScreen botId="bot_1" labels={labels} streamURL={streamURL} />);
        await act(async () => { await Promise.resolve(); });
        // The stream is up but nothing is painted yet: the picture on screen
        // is still the one the frame route called stale.
        expect(takeover().disabled).toBe(true);

        fireEvent.click(screen.getByTestId('h264-frame'));
        await act(async () => { await Promise.resolve(); });
        expect(takeover().disabled).toBe(false);
        expect(pictureBox()).not.toContain('is-stale');
    });
});
