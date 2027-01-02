// Pure helpers for the in-page H.264 desktop player (DesktopBotH264Player).
// These mirror the wire protocol of the gate's h264.html page
// (desktopd/image/desktop_supervisor.py H264_PLAYER) so the player logic can
// run inside the app document: under WebView2 composition hosting the
// cross-origin iframe's OOPIF dies on layout transitions and never
// respawns, so the player cannot live in an iframe at all.

export type H264VideoHeader = { key?: boolean; codec?: string; ts?: number; seq?: number };

export type H264PageParams = {
    wantInput: boolean;
    vnc: string;
    mse: boolean;
    w: number;
    fps: number;
};

// h264PageParams reads the player's own query off an h264.html URL. A URL
// that cannot be parsed behaves like a plain watch page.
export function h264PageParams(pageURL: string): H264PageParams {
    try {
        const q = new URL(pageURL).searchParams;
        return {
            wantInput: q.get('view_only') === '0',
            vnc: q.get('vnc') || '',
            mse: q.get('mse') === '1',
            w: Math.max(0, parseInt(q.get('w') || '0', 10) || 0),
            fps: Math.max(0, parseInt(q.get('fps') || '0', 10) || 0),
        };
    } catch {
        return { wantInput: false, vnc: '', mse: false, w: 0, fps: 0 };
    }
}

// h264SocketURL derives the video WebSocket URL from the player page URL:
// same directory, /h264.html -> /h264, http(s) -> ws(s). Only the stream
// parameters ride the socket (mse/input/w/fps); view_only and the noVNC
// fallback belong to the page, matching the iframe player's behaviour.
export function h264SocketURL(pageURL: string, useMSE: boolean, wantInput: boolean, widthOverride?: number): string {
    const u = new URL(pageURL);
    u.protocol = u.protocol === 'https:' || u.protocol === 'wss:' ? 'wss:' : 'ws:';
    u.pathname = /h264\.html$/.test(u.pathname)
        ? u.pathname.replace(/h264\.html$/, 'h264')
        : u.pathname.replace(/[^/]*$/, 'h264');
    u.hash = '';
    const q = u.searchParams;
    const out = new URLSearchParams();
    if (useMSE) out.set('mse', '1');
    if (wantInput) out.set('input', '1');
    const w = widthOverride && widthOverride > 0 ? Math.round(widthOverride) : parseInt(q.get('w') || '0', 10) || 0;
    if (w > 0) out.set('w', String(w - (w % 2)));
    const fps = parseInt(q.get('fps') || '0', 10) || 0;
    if (fps > 0) out.set('fps', String(fps));
    const ticket = q.get('ticket');
    if (ticket) out.set('ticket', ticket);
    const token = q.get('token');
    if (token) out.set('token', token);
    const sessionID = q.get('session_id');
    if (sessionID) out.set('session_id', sessionID);
    const relay = q.get('relay');
    if (relay) out.set('relay', relay);
    const bitrate = q.get('bitrate');
    if (bitrate) out.set('bitrate', bitrate);
    u.search = out.toString();
    return u.toString();
}

// mrdpSocketURL appends ?proto=mrdp2 onto the existing /h264 WebSocket URL.
// Legacy servers ignore the unknown query param and still reply with
// hello {proto: "maclaw-h264/1"}, avoiding RFC 6455 Sec-WebSocket-Protocol
// handshake errors in browsers.
export function mrdpSocketURL(pageURL: string, useMSE: boolean, wantInput: boolean, widthOverride?: number): string {
    const u = new URL(h264SocketURL(pageURL, useMSE, wantInput, widthOverride));
    u.searchParams.set('proto', 'mrdp2');
    return u.toString();
}

// mrdpIsHelloAck returns true when a decoded control payload negotiates MRDP/2 or MRDP/3.
export function mrdpIsHelloAck(msg: { proto?: unknown } | null | undefined): boolean {
    return !!msg && (msg.proto === 'mrdp/2' || msg.proto === 'mrdp/3');
}

// mrdpClipboardShouldSkip prevents bidirectional clipboard echo loops.
export function mrdpClipboardShouldSkip(
    sessionID: string,
    lastSHA256: string,
    msg: { origin_session_id?: string; content_sha256?: string },
): boolean {
    if (sessionID && msg.origin_session_id === sessionID) return true;
    if (lastSHA256 && msg.content_sha256 && msg.content_sha256 === lastSHA256) return true;
    return false;
}

// mrdpCanResizeDisplay restricts dynamic XRandR desktop resizing to desktop
// human-takeover sessions (observers and narrow mobile screens scale video only).
export function mrdpCanResizeDisplay(role: string, isMobile: boolean): boolean {
    return role === 'human_takeover' && !isMobile;
}

// mrdpCursorCSS builds a CSS cursor value from a cached hardware cursor PNG/data URL.
export function mrdpCursorCSS(dataURL: string, hotspotX: number, hotspotY: number): string {
    if (!dataURL) return 'auto';
    const hx = Math.max(0, Math.round(hotspotX || 0));
    const hy = Math.max(0, Math.round(hotspotY || 0));
    return `url("${dataURL}") ${hx} ${hy}, auto`;
}

// mrdpTextCommitPayload formats a host IME compositionend commit for MRDP/2.
export function mrdpTextCommitPayload(text: string): { text_utf8: string } | null {
    if (!text) return null;
    return { text_utf8: text };
}

// h264AudioURL derives the sound-card stream from the player page URL: same
// directory and the same query (the handoff token rides the path), http(s)
// kept so a plain <audio> element can play the WebM/Opus stream the gate's
// /audio endpoint returns. A page without a usable URL yields "".
export function h264AudioURL(pageURL: string): string {
    try {
        const u = new URL(pageURL);
        u.pathname = /h264\.html$/.test(u.pathname)
            ? u.pathname.replace(/h264\.html$/, 'audio')
            : u.pathname.replace(/[^/]*$/, 'audio');
        u.hash = '';
        return u.toString();
    } catch {
        return '';
    }
}

// h264VideoMessage splits the binary frame envelope: uint32 header length,
// uint32 payload length, JSON header, Annex B payload.
export function h264VideoMessage(buf: ArrayBuffer): { h: H264VideoHeader; data: Uint8Array } {
    const dv = new DataView(buf);
    const hl = dv.getUint32(0);
    const pl = dv.getUint32(4);
    const h = JSON.parse(new TextDecoder().decode(new Uint8Array(buf, 8, hl))) as H264VideoHeader;
    return { h, data: new Uint8Array(buf, 8 + hl, pl) };
}

// One player notch is 100 CSS-pixel units. The backend turns each integer
// notch into a fifth of the device edge, so this accumulator must not emit
// device pixels and must not multiply by devicePixelRatio: deltaX/deltaY in
// pixel mode are already CSS pixels, the same space as getBoundingClientRect.
export const H264_WHEEL_UNIT = 100;

// Firefox often reports one mouse notch as 3 lines. 33 * 3 is one player
// notch. This is not the CSS line height (16): that scale belongs to the
// picture path, which converts to device pixels instead of notches.
export const H264_WHEEL_LINE_UNITS = 33;

// Used only when the surface has no CSS size yet. A real page uses the
// letterboxed surface, so one page-mode notch crosses what is on screen.
export const H264_WHEEL_PAGE_FALLBACK = 400;

// Matches redroidH264WheelMaxNotches. A stuck wheel or a huge delta must
// not emit more notches than one swipe will keep.
export const H264_WHEEL_MAX_NOTCHES = 8;

// How many wheel gestures may sit in one flush. A trackpad coast emits a
// notch per frame, and each new point used to append. Eight is about a
// second of distinct flicks; a longer coast keeps the newest instead of
// growing the queue the device is still draining after the finger stopped.
export const H264_WHEEL_QUEUE_CAP = 8;

// h264WheelAccumulate folds a wheel event into integer notches and keeps the
// sub-notch remainder for the next trackpad step. A non-finite delta is
// ignored and does not poison the remainder. A remainder that is already
// non-finite is dropped before the new event is applied.
export function h264WheelAccumulate(
    accX: number,
    accY: number,
    deltaX: number,
    deltaY: number,
    deltaMode: number,
    viewport: { w: number; h: number } = { w: 0, h: 0 },
): { accX: number; accY: number; dx: number; dy: number } {
    let x = Number.isFinite(accX) ? accX : 0;
    let y = Number.isFinite(accY) ? accY : 0;
    if (!Number.isFinite(deltaX) || !Number.isFinite(deltaY)) {
        return { accX: x, accY: y, dx: 0, dy: 0 };
    }
    let scaleX = 1;
    let scaleY = 1;
    if (deltaMode === 1) {
        scaleX = H264_WHEEL_LINE_UNITS;
        scaleY = H264_WHEEL_LINE_UNITS;
    } else if (deltaMode === 2) {
        scaleX = viewport.w > 0 && Number.isFinite(viewport.w) ? viewport.w : H264_WHEEL_PAGE_FALLBACK;
        scaleY = viewport.h > 0 && Number.isFinite(viewport.h) ? viewport.h : H264_WHEEL_PAGE_FALLBACK;
    }
    const cap = H264_WHEEL_MAX_NOTCHES * H264_WHEEL_UNIT;
    const clamp = (v: number) => Math.max(-cap, Math.min(cap, v));
    x = clamp(x + clamp(deltaX * scaleX));
    y = clamp(y + clamp(deltaY * scaleY));
    const dx = Math.trunc(x / H264_WHEEL_UNIT);
    const dy = Math.trunc(y / H264_WHEEL_UNIT);
    return {
        accX: x - dx * H264_WHEEL_UNIT,
        accY: y - dy * H264_WHEEL_UNIT,
        dx,
        dy,
    };
}

const wheelNotch = (v: number) => {
    const n = Math.trunc(Number.isFinite(v) ? v : 0);
    return Math.max(-H264_WHEEL_MAX_NOTCHES, Math.min(H264_WHEEL_MAX_NOTCHES, n));
};

// h264WheelFold keeps a coast from growing the flush queue. A wheel at the
// same point as the last queued wheel adds into that gesture, still inside
// the per-swipe notch cap. A wheel at a new point is queued until the cap;
// past the cap it replaces the last gesture, so the newest flick is the one
// that still travels and the older ones are not a second of backlog.
export function h264WheelFold(
    pending: Array<Record<string, unknown>>,
    ev: Record<string, unknown>,
    cap = H264_WHEEL_QUEUE_CAP,
): Array<Record<string, unknown>> {
    const limit = cap > 0 && Number.isFinite(cap) ? cap : H264_WHEEL_QUEUE_CAP;
    let last = -1;
    let wheels = 0;
    for (let i = 0; i < pending.length; i++) {
        if (pending[i].t !== 'wheel') continue;
        wheels += 1;
        last = i;
    }
    if (last >= 0 && pending[last].x === ev.x && pending[last].y === ev.y) {
        const next = pending.slice();
        next[last] = Object.assign({}, pending[last], {
            dx: wheelNotch(wheelNotch(Number(pending[last].dx)) + wheelNotch(Number(ev.dx))),
            dy: wheelNotch(wheelNotch(Number(pending[last].dy)) + wheelNotch(Number(ev.dy))),
        });
        return next;
    }
    if (wheels < limit || last < 0) return pending.concat(ev);
    const next = pending.slice();
    next[last] = ev;
    return next;
}

// h264SurfacePoint maps a client coordinate onto normalized video space for
// an object-fit:contain surface (letterboxing included).
export function h264SurfacePoint(
    rect: { left: number; top: number; width: number; height: number },
    videoW: number,
    videoH: number,
    clientX: number,
    clientY: number,
): { x: number; y: number } {
    const w = videoW || 1;
    const h = videoH || 1;
    const s = Math.min(rect.width / w, rect.height / h) || 1;
    const ox = (rect.width - w * s) / 2;
    const oy = (rect.height - h * s) / 2;
    return {
        x: Math.min(1, Math.max(0, (clientX - rect.left - ox) / (w * s))),
        y: Math.min(1, Math.max(0, (clientY - rect.top - oy) / (h * s))),
    };
}

export const H264_BUTTONS: Record<number, number> = { 0: 1, 1: 2, 2: 3, 3: 8, 4: 9 };

export const H264_IS_MAC = /Mac|iPhone|iPad/.test(typeof navigator !== 'undefined' ? navigator.platform || '' : '');

export function h264MapCode(code: string, isMac: boolean): string {
    if (isMac && code === 'MetaLeft') return 'ControlLeft';
    if (isMac && code === 'MetaRight') return 'ControlRight';
    return code;
}


// h264DropName is the client half of the supervisor's h264_drop_name.
// A path, Windows drive, NUL, control character, shell metacharacter, or
// device name never leaves the player. The server still rejects the same
// shapes; this only stops a bad name from being sent.
export function h264DropName(raw: string): string {
    let name = String(raw || '').replace(/\0/g, '').replace(/\\/g, '/');
    if (name.length >= 2 && name[1] === ':' && /[A-Za-z]/.test(name[0])) name = name.slice(2);
    name = (name.split('/').pop() || '').trim().replace(/[. ]+$/g, '');
    if (!name || name === '.' || name === '..' || name.startsWith('.') || name.length > 180) return '';
    if (/[\u0000-\u001f\\/:*?"<>|;$`!&]/.test(name)) return '';
    const stem = name.split('.')[0].replace(/[. ]+$/g, '').toLowerCase();
    if (/^(con|prn|aux|nul|com[1-9]|lpt[1-9])$/.test(stem)) return '';
    return name;
}
