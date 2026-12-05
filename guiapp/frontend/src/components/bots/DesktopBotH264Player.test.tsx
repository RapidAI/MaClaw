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
    send() {}
    close() {
        if (this.readyState >= 2) return;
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
});
