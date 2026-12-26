// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { act, render } from '@testing-library/react';
import { DesktopBotH264Player } from './DesktopBotH264Player';

vi.mock('../../../wailsjs/go/main/App', () => ({
    LogFrontendDiagnostic: () => Promise.resolve(),
}));

// The player needs a decoder to consider H.264 at all; without one it
// hands over to noVNC before it ever opens a socket.
class FakeVideoDecoder {
    state = 'configured';
    decodeQueueSize = 0;
    configure() {}
    decode() {}
    reset() {}
    close() {}
}

class FakeSocket {
    static CONNECTING = 0;
    static OPEN = 1;
    static CLOSING = 2;
    static CLOSED = 3;
    url: string;
    binaryType = '';
    readyState = 0;
    onopen: (() => void) | null = null;
    onmessage: ((ev: { data: unknown }) => void) | null = null;
    onclose: ((e?: { code?: number; wasClean?: boolean }) => void) | null = null;
    onerror: (() => void) | null = null;
    constructor(url: string) {
        this.url = url;
        sockets.push(this);
    }
    sent: string[] = [];
    send(data: string) { this.sent.push(data); }
    close() {
        if (this.readyState >= 2) return;
        // A real close() returns at CLOSING. CLOSED and onclose come later.
        this.readyState = 2;
        if (this.holdClose) return;
        this.readyState = 3;
        this.onclose?.({ code: 1006, wasClean: false });
    }
    // A real WebSocket close is asynchronous. Tests that need the gap
    // between close() and onclose set this, then call finishClose().
    holdClose = false;
    finishClose() {
        this.readyState = 3;
        this.onclose?.({ code: 1006, wasClean: false });
    }
    open() {
        this.readyState = 1;
        this.onopen?.();
    }
    message(data: unknown) {
        this.onmessage?.({ data });
    }
}

const sockets: FakeSocket[] = [];

const PAGE = 'http://hub.example/api/v1/desktop-handoff/abc/h264.html?view_only=1&vnc=vnc.html%3Fautoconnect%3D1';
// An android device has no noVNC page: its stream URL carries no vnc
// query, and the caller still has to learn that the stream is silent.
const PHONE_PAGE = 'http://desktop.example/v1/desktops/tunnel/0123456789abcdef/h264/h264.html?view_only=1';

beforeEach(() => {
    sockets.length = 0;
    vi.stubGlobal('VideoDecoder', FakeVideoDecoder);
    vi.stubGlobal('EncodedVideoChunk', class { constructor(_init: unknown) {} });
    vi.stubGlobal('WebSocket', FakeSocket);
});

describe('DesktopBotH264Player', () => {
    it('asks the parent before handing over to noVNC, and keeps the stream retrying', async () => {
        const onStreamFailed = vi.fn();
        const onUnsupported = vi.fn();
        vi.useFakeTimers();
        try {
            render(<DesktopBotH264Player url={PAGE} streamWidth={0} onStreamFailed={onStreamFailed} onUnsupported={onUnsupported} />);
            await act(async () => { await Promise.resolve(); });
            expect(sockets.length).toBe(1);
            expect(sockets[0].url).toContain('/api/v1/desktop-handoff/abc/h264');
            // Eight dead handshakes: the channel never opened, so the noVNC
            // page on the same token would answer 502 as well.
            for (let i = 0; i < 8; i++) {
                const sock = sockets[sockets.length - 1];
                await act(async () => { sock.close(); await vi.advanceTimersByTimeAsync(5000); });
            }
            expect(onStreamFailed).toHaveBeenCalledWith('vnc.html?autoconnect=1');
            // A browser that cannot decode H.264 is a different case: the
            // noVNC page is the only surface left.
            expect(onUnsupported).not.toHaveBeenCalled();
            // The player keeps retrying: the parent may refuse the handover.
            expect(sockets.length).toBeGreaterThan(1);
        } finally {
            vi.useRealTimers();
        }
    });

    it('reports a stream that opens but never paints', async () => {
        const onStreamFailed = vi.fn();
        vi.useFakeTimers();
        // The fake timers do not move performance.now(), and the player
        // measures its silence with it. Date.now() does move with them.
        const realPerformance = globalThis.performance;
        vi.stubGlobal('performance', { now: () => Date.now() });
        try {
            render(<DesktopBotH264Player url={PHONE_PAGE} streamWidth={0} onStreamFailed={onStreamFailed} silentFallbackMs={8000} />);
            await act(async () => { await Promise.resolve(); });
            const sock = sockets[sockets.length - 1];
            // The socket reaches the server, and no picture ever comes.
            await act(async () => { sock.open(); await vi.advanceTimersByTimeAsync(9000); });
            expect(onStreamFailed).toHaveBeenCalledWith('');
        } finally {
            vi.stubGlobal('performance', realPerformance);
            vi.useRealTimers();
        }
    });

    it('reports a stopped display and never asks for the noVNC page', async () => {
        const onStopped = vi.fn();
        const onStreamFailed = vi.fn();
        const onUnsupported = vi.fn();
        vi.useFakeTimers();
        try {
            render(<DesktopBotH264Player url={PAGE} streamWidth={0} onStopped={onStopped} onStreamFailed={onStreamFailed} onUnsupported={onUnsupported} />);
            await act(async () => { await Promise.resolve(); });
            const sock = sockets[sockets.length - 1];
            await act(async () => {
                sock.message(JSON.stringify({ type: 'hello', proto: 'maclaw-h264/1', display_state: 'display_stopped' }));
            });
            expect(onStopped).toHaveBeenCalledTimes(1);
            await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
            // A display that is not running is not a channel failure: the
            // noVNC page has no live tunnel either.
            expect(onStreamFailed).not.toHaveBeenCalled();
            expect(onUnsupported).not.toHaveBeenCalled();
        } finally {
            vi.useRealTimers();
        }
    });

    it('does not send a queued wheel after the socket drops or the lease is taken', async () => {
        const live = PAGE.replace('view_only=1', 'view_only=0');
        vi.useFakeTimers();
        try {
            render(<DesktopBotH264Player url={live} streamWidth={0} />);
            await act(async () => { await Promise.resolve(); });
            const sock = sockets[sockets.length - 1];
            const surface = document.querySelector('canvas') as HTMLCanvasElement;
            vi.spyOn(surface, 'getBoundingClientRect').mockReturnValue({
                width: 800, height: 600, left: 0, top: 0, right: 800, bottom: 600, x: 0, y: 0, toJSON: () => ({}),
            } as DOMRect);
            await act(async () => {
                sock.open();
                sock.message(JSON.stringify({ type: 'hello', proto: 'maclaw-h264/1', input: true, width: 1280, height: 720 }));
            });

            // Below one notch: the remainder belongs to this socket.
            surface.dispatchEvent(new WheelEvent('wheel', { deltaY: 40, deltaMode: 0, clientX: 10, clientY: 10, cancelable: true, bubbles: true }));
            sock.close();
            await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
            const next = sockets[sockets.length - 1];
            await act(async () => {
                next.open();
                next.message(JSON.stringify({ type: 'hello', proto: 'maclaw-h264/1', input: true, width: 1280, height: 720 }));
            });
            next.sent.length = 0;
            // 80 more would have finished the old 40. It must start clean.
            surface.dispatchEvent(new WheelEvent('wheel', { deltaY: 80, deltaMode: 0, clientX: 10, clientY: 10, cancelable: true, bubbles: true }));
            await act(async () => { await Promise.resolve(); });
            expect(next.sent.some(raw => raw.includes('"t":"wheel"'))).toBe(false);

            // A full notch is queued, then the lease is taken before the flush.
            surface.dispatchEvent(new WheelEvent('wheel', { deltaY: 120, deltaMode: 0, clientX: 10, clientY: 10, cancelable: true, bubbles: true }));
            next.message(JSON.stringify({ type: 'lease', holder: 'other', input: false }));
            await act(async () => { await Promise.resolve(); });
            expect(next.sent.some(raw => raw.includes('"t":"wheel"'))).toBe(false);

            // A wheel that crossed a notch is already in the microtask queue.
            // Closing the socket before that flush must not deliver it.
            next.message(JSON.stringify({ type: 'lease', holder: 'you', input: true }));
            surface.dispatchEvent(new WheelEvent('wheel', { deltaY: 120, deltaMode: 0, clientX: 10, clientY: 10, cancelable: true, bubbles: true }));
            next.close();
            await act(async () => { await Promise.resolve(); });
            expect(next.sent.some(raw => raw.includes('"t":"wheel"'))).toBe(false);
        } finally {
            vi.useRealTimers();
        }
    });

    it('does not send a queued wheel after the player unmounts before the socket closes', async () => {
        const live = PAGE.replace('view_only=1', 'view_only=0');
        const view = render(<DesktopBotH264Player url={live} streamWidth={0} />);
        await act(async () => { await Promise.resolve(); });
        const sock = sockets[sockets.length - 1];
        sock.holdClose = true;
        const surface = document.querySelector('canvas') as HTMLCanvasElement;
        vi.spyOn(surface, 'getBoundingClientRect').mockReturnValue({
            width: 800, height: 600, left: 0, top: 0, right: 800, bottom: 600, x: 0, y: 0, toJSON: () => ({}),
        } as DOMRect);
        await act(async () => {
            sock.open();
            sock.message(JSON.stringify({ type: 'hello', proto: 'maclaw-h264/1', input: true, width: 1280, height: 720 }));
        });
        surface.dispatchEvent(new WheelEvent('wheel', { deltaY: 120, deltaMode: 0, clientX: 10, clientY: 10, cancelable: true, bubbles: true }));
        view.unmount();
        await act(async () => { await Promise.resolve(); });
        expect(sock.sent.some(raw => raw.includes('"t":"wheel"'))).toBe(false);
        sock.finishClose();
    });

    it('leaves the wheel to the parent when the player is told not to own it', async () => {
        const live = PAGE.replace('view_only=1', 'view_only=0');
        render(<DesktopBotH264Player url={live} streamWidth={0} wheelEnabled={false} />);
        await act(async () => { await Promise.resolve(); });
        const sock = sockets[sockets.length - 1];
        const surface = document.querySelector('canvas') as HTMLCanvasElement;
        vi.spyOn(surface, 'getBoundingClientRect').mockReturnValue({
            width: 800, height: 600, left: 0, top: 0, right: 800, bottom: 600, x: 0, y: 0, toJSON: () => ({}),
        } as DOMRect);
        await act(async () => {
            sock.open();
            sock.message(JSON.stringify({ type: 'hello', proto: 'maclaw-h264/1', input: true, width: 1280, height: 720 }));
        });
        sock.sent.length = 0;
        // The outer android box owns this wheel. The player must not cancel
        // the panel scroll, and must not send a notch of its own.
        const wheel = new WheelEvent('wheel', { deltaY: 120, deltaMode: 0, clientX: 10, clientY: 10, cancelable: true, bubbles: true });
        surface.dispatchEvent(wheel);
        await act(async () => { await Promise.resolve(); });
        expect(wheel.defaultPrevented).toBe(false);
        expect(sock.sent.some(raw => raw.includes('"t":"wheel"'))).toBe(false);
    });

    it('does not accept a wheel after the socket drops and before it reconnects', async () => {
        const live = PAGE.replace('view_only=1', 'view_only=0');
        vi.useFakeTimers();
        try {
            render(<DesktopBotH264Player url={live} streamWidth={0} />);
            await act(async () => { await Promise.resolve(); });
            const sock = sockets[sockets.length - 1];
            const surface = document.querySelector('canvas') as HTMLCanvasElement;
            vi.spyOn(surface, 'getBoundingClientRect').mockReturnValue({
                width: 800, height: 600, left: 0, top: 0, right: 800, bottom: 600, x: 0, y: 0, toJSON: () => ({}),
            } as DOMRect);
            await act(async () => {
                sock.open();
                sock.message(JSON.stringify({ type: 'hello', proto: 'maclaw-h264/1', input: true, width: 1280, height: 720 }));
            });
            sock.close();
            // The parent was told the picture died. A wheel in the gap before
            // the next socket opens must not cancel the page or start a notch
            // the reconnect would then send.
            const late = new WheelEvent('wheel', { deltaY: 120, deltaMode: 0, clientX: 10, clientY: 10, cancelable: true, bubbles: true });
            surface.dispatchEvent(late);
            expect(late.defaultPrevented).toBe(false);
            await act(async () => { await vi.advanceTimersByTimeAsync(500); });
            const next = sockets[sockets.length - 1];
            await act(async () => {
                next.open();
                next.message(JSON.stringify({ type: 'hello', proto: 'maclaw-h264/1', input: true, width: 1280, height: 720 }));
            });
            next.sent.length = 0;
            surface.dispatchEvent(new WheelEvent('wheel', { deltaY: 40, deltaMode: 0, clientX: 10, clientY: 10, cancelable: true, bubbles: true }));
            await act(async () => { await Promise.resolve(); });
            expect(next.sent.some(raw => raw.includes('"t":"wheel"'))).toBe(false);
            // The gap notch must stay dropped, but the reopened socket has
            // to accept a new wheel. Leaving the listener off would make
            // every later scroll a no-op until the component remounts.
            const again = new WheelEvent('wheel', { deltaY: 120, deltaMode: 0, clientX: 10, clientY: 10, cancelable: true, bubbles: true });
            surface.dispatchEvent(again);
            await act(async () => { await Promise.resolve(); });
            expect(again.defaultPrevented).toBe(true);
            expect(next.sent.some(raw => raw.includes('"t":"wheel"'))).toBe(true);
        } finally {
            vi.useRealTimers();
        }
    });

    it('does not cancel the panel scroll while close has not yet fired', async () => {
        const live = PAGE.replace('view_only=1', 'view_only=0');
        render(<DesktopBotH264Player url={live} streamWidth={0} />);
        await act(async () => { await Promise.resolve(); });
        const sock = sockets[sockets.length - 1];
        const surface = document.querySelector('canvas') as HTMLCanvasElement;
        vi.spyOn(surface, 'getBoundingClientRect').mockReturnValue({
            width: 800, height: 600, left: 0, top: 0, right: 800, bottom: 600, x: 0, y: 0, toJSON: () => ({}),
        } as DOMRect);
        await act(async () => {
            sock.open();
            sock.message(JSON.stringify({ type: 'hello', proto: 'maclaw-h264/1', input: true, width: 1280, height: 720 }));
        });
        // close() has returned, onclose has not. The listener is still
        // attached and inputOn is still true. The panel scroll must win.
        sock.holdClose = true;
        sock.close();
        const gap = new WheelEvent('wheel', { deltaY: 120, deltaMode: 0, clientX: 10, clientY: 10, cancelable: true, bubbles: true });
        surface.dispatchEvent(gap);
        expect(gap.defaultPrevented).toBe(false);
        expect(sock.sent.some(raw => raw.includes('"t":"wheel"'))).toBe(false);
        sock.finishClose();
    });

    it('folds a trackpad coast so one flush cannot grow without bound', async () => {
        const live = PAGE.replace('view_only=1', 'view_only=0');
        render(<DesktopBotH264Player url={live} streamWidth={0} />);
        await act(async () => { await Promise.resolve(); });
        const sock = sockets[sockets.length - 1];
        const surface = document.querySelector('canvas') as HTMLCanvasElement;
        vi.spyOn(surface, 'getBoundingClientRect').mockReturnValue({
            width: 800, height: 600, left: 0, top: 0, right: 800, bottom: 600, x: 0, y: 0, toJSON: () => ({}),
        } as DOMRect);
        await act(async () => {
            sock.open();
            sock.message(JSON.stringify({ type: 'hello', proto: 'maclaw-h264/1', input: true, width: 1280, height: 720 }));
        });

        // One point, forty notches, before the microtask flushes. They are
        // one gesture, and that gesture stays inside eight notches.
        for (let i = 0; i < 40; i++) {
            surface.dispatchEvent(new WheelEvent('wheel', { deltaY: 100, deltaMode: 0, clientX: 400, clientY: 300, cancelable: true, bubbles: true }));
        }
        await act(async () => { await Promise.resolve(); });
        const folded = sock.sent.map(raw => JSON.parse(raw) as { events?: Array<{ t: string; dy?: number }> })
            .flatMap(msg => msg.events ?? [])
            .filter(ev => ev.t === 'wheel');
        expect(folded).toHaveLength(1);
        expect(folded[0].dy).toBe(8);

        sock.sent.length = 0;
        // A coast that jumps a pixel each frame must not append forty
        // gestures. Eight is the flush cap; the newest point is the one
        // that still travels.
        for (let i = 0; i < 40; i++) {
            surface.dispatchEvent(new WheelEvent('wheel', { deltaY: 100, deltaMode: 0, clientX: 100 + i, clientY: 300, cancelable: true, bubbles: true }));
        }
        await act(async () => { await Promise.resolve(); });
        const coast = sock.sent.map(raw => JSON.parse(raw) as { events?: Array<{ t: string }> })
            .flatMap(msg => msg.events ?? [])
            .filter(ev => ev.t === 'wheel');
        expect(coast.length).toBeLessThanOrEqual(8);
        expect(coast).toHaveLength(8);
    });
});
