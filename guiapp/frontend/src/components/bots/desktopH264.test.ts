import { describe, expect, it } from 'vitest';
import { h264AudioURL, h264DropName, h264MapCode, h264PageParams, h264SocketURL, h264SurfacePoint, h264VideoMessage, h264WheelAccumulate, h264WheelFold, mrdpCanResizeDisplay, mrdpClipboardShouldSkip, mrdpCursorCSS, mrdpIsHelloAck, mrdpSocketURL, mrdpTextCommitPayload } from './desktopH264';

describe('h264PageParams', () => {
    it('reads the player query off the page URL', () => {
        const p = h264PageParams('https://hub.example/api/v1/desktop-handoff/tok/h264.html?view_only=0&vnc=vnc.html&w=1920&fps=10&mse=1');
        expect(p).toEqual({ wantInput: true, vnc: 'vnc.html', mse: true, w: 1920, fps: 10 });
    });

    it('treats a watch page as no-input and a bad URL as empty', () => {
        expect(h264PageParams('https://hub.example/x/h264.html?view_only=1&w=640').wantInput).toBe(false);
        const bad = h264PageParams('not a url');
        expect(bad).toEqual({ wantInput: false, vnc: '', mse: false, w: 0, fps: 0 });
    });
});

describe('h264SocketURL', () => {
    const page = 'https://hub.example/api/v1/desktop-handoff/tok/h264.html?view_only=1&vnc=vnc.html&w=640&fps=10#frag';

    it('swaps the page path and scheme and forwards only stream params', () => {
        const ws = h264SocketURL(page, false, false);
        expect(ws).toBe('wss://hub.example/api/v1/desktop-handoff/tok/h264?w=640&fps=10');
    });

    it('adds mse/input flags and applies the width override', () => {
        const ws = h264SocketURL(page, true, true, 1800);
        const u = new URL(ws);
        expect(u.searchParams.get('mse')).toBe('1');
        expect(u.searchParams.get('input')).toBe('1');
        expect(u.searchParams.get('w')).toBe('1800');
        expect(u.searchParams.get('fps')).toBe('10');
        expect(u.searchParams.get('view_only')).toBeNull();
        expect(u.searchParams.get('vnc')).toBeNull();
    });

    it('keeps H.264 widths even', () => {
        expect(new URL(h264SocketURL(page, false, false, 801)).searchParams.get('w')).toBe('800');
    });

    it('appends proto=mrdp2 without altering existing stream params', () => {
        const ws = mrdpSocketURL(page, false, true, 1280);
        const u = new URL(ws);
        expect(u.searchParams.get('proto')).toBe('mrdp2');
        expect(u.searchParams.get('input')).toBe('1');
        expect(u.searchParams.get('w')).toBe('1280');
        expect(mrdpIsHelloAck({ proto: 'mrdp/2' })).toBe(true);
        expect(mrdpIsHelloAck({ proto: 'maclaw-h264/1' })).toBe(false);
        expect(mrdpClipboardShouldSkip('s1', 'h1', { origin_session_id: 's1' })).toBe(true);
        expect(mrdpClipboardShouldSkip('s2', 'h1', { origin_session_id: 's1', content_sha256: 'h1' })).toBe(true);
        expect(mrdpClipboardShouldSkip('s2', 'h1', { origin_session_id: 's1', content_sha256: 'h2' })).toBe(false);
        expect(mrdpCanResizeDisplay('human_takeover', false)).toBe(true);
        expect(mrdpCanResizeDisplay('human_takeover', true)).toBe(false);
        expect(mrdpCanResizeDisplay('observer', false)).toBe(false);
        expect(mrdpCursorCSS('data:image/png;base64,AA==', 4.6, 2.1)).toBe('url("data:image/png;base64,AA==") 5 2, auto');
        expect(mrdpCursorCSS('', 0, 0)).toBe('auto');
        expect(mrdpTextCommitPayload('你好')).toEqual({ text_utf8: '你好' });
        expect(mrdpTextCommitPayload('')).toBeNull();
    });
});

describe('h264AudioURL', () => {
    it('keeps the handoff path and query, and swaps only the page name', () => {
        const audio = h264AudioURL('https://hub.example/api/v1/desktop-handoff/tok/h264.html?view_only=1&w=640#frag');
        expect(audio).toBe('https://hub.example/api/v1/desktop-handoff/tok/audio?view_only=1&w=640');
    });

    it('does not invent a stream for a page that is not a URL', () => {
        expect(h264AudioURL('not a url')).toBe('');
        expect(h264AudioURL('')).toBe('');
    });
});

describe('h264VideoMessage', () => {
    it('splits the header/payload envelope', () => {
        const header = new TextEncoder().encode(JSON.stringify({ key: true, codec: 'avc1.42C029', seq: 7 }));
        const payload = new Uint8Array([1, 2, 3, 4]);
        const buf = new ArrayBuffer(8 + header.length + payload.length);
        const dv = new DataView(buf);
        dv.setUint32(0, header.length);
        dv.setUint32(4, payload.length);
        new Uint8Array(buf, 8, header.length).set(header);
        new Uint8Array(buf, 8 + header.length, payload.length).set(payload);
        const { h, data } = h264VideoMessage(buf);
        expect(h.key).toBe(true);
        expect(h.seq).toBe(7);
        expect(Array.from(data)).toEqual([1, 2, 3, 4]);
    });
});

describe('h264SurfacePoint', () => {
    const rect = { left: 10, top: 20, width: 800, height: 600 };

    it('maps the video centre to 0.5/0.5 inside a letterboxed surface', () => {
        // 400x200 video in an 800x600 surface scales to 800x400, centered
        // vertically with a 100px gutter.
        const p = h264SurfacePoint(rect, 400, 200, 10 + 400, 20 + 300);
        expect(p.x).toBeCloseTo(0.5);
        expect(p.y).toBeCloseTo(0.5);
    });

    it('clamps points inside the letterbox gutter to the edge', () => {
        const p = h264SurfacePoint(rect, 400, 200, 10 + 400, 20 + 10);
        expect(p.x).toBeCloseTo(0.5);
        expect(p.y).toBe(0);
    });
});

describe('h264MapCode', () => {
    it('maps Meta to Control on macOS only', () => {
        expect(h264MapCode('MetaLeft', true)).toBe('ControlLeft');
        expect(h264MapCode('MetaRight', true)).toBe('ControlRight');
        expect(h264MapCode('MetaLeft', false)).toBe('MetaLeft');
        expect(h264MapCode('KeyA', true)).toBe('KeyA');
    });
});


describe('h264WheelAccumulate', () => {
    it('keeps a trackpad remainder and emits one notch after 100 CSS pixels', () => {
        const first = h264WheelAccumulate(0, 0, 0, 40, 0);
        expect(first).toEqual({ accX: 0, accY: 40, dx: 0, dy: 0 });
        const second = h264WheelAccumulate(first.accX, first.accY, 0, 70, 0);
        expect(second).toEqual({ accX: 0, accY: 10, dx: 0, dy: 1 });
        // The leftover is not dropped, so the next small step still counts.
        const third = h264WheelAccumulate(second.accX, second.accY, 0, 90, 0);
        expect(third.dy).toBe(1);
        expect(third.accY).toBe(0);
    });

    it('scales lines and pages without multiplying by devicePixelRatio', () => {
        // Three Firefox lines (33 each) are one notch. Pixel mode is already
        // CSS pixels, so a 2x display must not be scaled again here.
        expect(h264WheelAccumulate(0, 0, 0, 3, 1)).toEqual({ accX: 0, accY: 99, dx: 0, dy: 0 });
        expect(h264WheelAccumulate(0, 0, 0, 120, 0, { w: 2, h: 2 })).toEqual({ accX: 0, accY: 20, dx: 0, dy: 1 });
        // Page mode uses the on-screen CSS box, not the device bitmap.
        const page = h264WheelAccumulate(0, 0, 0, 1, 2, { w: 320, h: 180 });
        expect(page.dy).toBe(1);
        expect(page.accY).toBe(80);
    });

    it('drops NaN and Infinity without poisoning the remainder', () => {
        const kept = h264WheelAccumulate(40, -20, Number.NaN, 50, 0);
        expect(kept).toEqual({ accX: 40, accY: -20, dx: 0, dy: 0 });
        const inf = h264WheelAccumulate(40, -20, 10, Number.POSITIVE_INFINITY, 0);
        expect(inf).toEqual({ accX: 40, accY: -20, dx: 0, dy: 0 });
        // A remainder that was already poisoned is discarded, then the new
        // finite step starts a fresh accumulator.
        const healed = h264WheelAccumulate(Number.NaN, Number.NEGATIVE_INFINITY, 0, 40, 0);
        expect(healed).toEqual({ accX: 0, accY: 40, dx: 0, dy: 0 });
    });

    it('caps a huge delta to eight notches and keeps a finite remainder', () => {
        const huge = h264WheelAccumulate(0, 0, 0, 1e16, 0);
        expect(huge.dy).toBe(8);
        expect(huge.accY).toBe(0);
        expect(Number.isFinite(huge.accX)).toBe(true);
        expect(Number.isFinite(huge.accY)).toBe(true);
        const page = h264WheelAccumulate(0, 90, -1, 0, 2, { w: 1e12, h: 1e12 });
        expect(page.dx).toBe(-8);
        expect(page.accX).toBe(0);
        // The untouched axis keeps its sub-notch remainder.
        expect(page.accY).toBe(90);
    });
});

describe('h264WheelFold', () => {
    const wheel = (x: number, y: number, dy: number) => ({ t: 'wheel', x, y, dx: 0, dy });

    it('adds a coast at one point into the last gesture and stays inside eight notches', () => {
        let pending: Array<Record<string, unknown>> = [wheel(0.5, 0.5, 8)];
        pending = h264WheelFold(pending, wheel(0.5, 0.5, 8));
        expect(pending).toEqual([wheel(0.5, 0.5, 8)]);
    });

    it('stops appending once a coast has a second of distinct points', () => {
        let pending: Array<Record<string, unknown>> = [{ t: 'move', x: 0.1, y: 0.1 }];
        for (let i = 0; i < 40; i++) pending = h264WheelFold(pending, wheel(i / 100, 0.2, 1));
        const wheels = pending.filter(ev => ev.t === 'wheel');
        expect(wheels).toHaveLength(8);
        expect(wheels[7]).toEqual(wheel(0.39, 0.2, 1));
        expect(pending[0]).toEqual({ t: 'move', x: 0.1, y: 0.1 });
    });
});

describe('h264DropName', () => {
    it('keeps a plain basename and strips a path or drive', () => {
        expect(h264DropName('notes.txt')).toBe('notes.txt');
        expect(h264DropName('../../etc/passwd')).toBe('passwd');
        expect(h264DropName('C:\\Windows\\notepad.exe')).toBe('notepad.exe');
        expect(h264DropName('C:notepad.exe')).toBe('notepad.exe');
    });

    it('refuses traversal leftovers, hidden names, devices, and shell characters', () => {
        expect(h264DropName('..')).toBe('');
        expect(h264DropName('.')).toBe('');
        expect(h264DropName('.secret')).toBe('');
        expect(h264DropName('CON.txt')).toBe('');
        expect(h264DropName('a;b.txt')).toBe('');
        // A NUL is stripped before the name is judged, so it cannot truncate
        // what the kernel would see. The remaining name is what gets sent.
        expect(h264DropName('a\u0000b.txt')).toBe('ab.txt');
        expect(h264DropName('')).toBe('');
    });
});
