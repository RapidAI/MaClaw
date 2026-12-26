import { useEffect, useMemo, useRef, useState } from 'react';
import { LogFrontendDiagnostic } from '../../../wailsjs/go/main/App';
import {
    H264_BUTTONS,
    H264_IS_MAC,
    h264MapCode,
    h264AudioURL,
    h264DropName,
    h264PageParams,
    h264SocketURL,
    h264SurfacePoint,
    h264VideoMessage,
} from './desktopH264';

// DesktopBotH264Player renders the desktop H.264 stream inside the app
// document — same wire protocol as the gate's h264.html page, but without
// an iframe. Under WebView2 composition hosting (RDP) the cross-origin
// player OOPIF dies on layout transitions (fullscreen/takeover) and
// subsequent OOPIFs never run script again; an in-document player keeps
// its browsing context, its decoder and its compositing layer alive
// through every stage transition.
type Props = {
    // The h264.html URL — the handoff token rides its path and the stream
    // parameters (view_only/w/fps/mse/vnc) ride its query, exactly like the
    // iframe src did.
    url: string;
    // The server's hello: the picture it sends and the device it shows. A
    // viewer that maps a touch onto the device needs the device size,
    // which the encoded picture alone does not carry.
    onHello?: (info: { width: number; height: number; deviceWidth: number; deviceHeight: number; deviceName: string }) => void;
    // Encoder width target for live renegotiation. Changing it reconnects
    // the video socket only — no remount, no layout transition.
    streamWidth: number;
    // Every video-socket close (like the iframe player's "disconnect"
    // postMessage); the parent re-checks the watch on it.
    onDisconnect?: () => void;
    // A picture reached the screen. The hello says the socket is up; this
    // says the picture moved. A parent that has to tell a live picture from
    // a channel that only hands out a hello needs this one.
    onFrame?: () => void;
    // The gate reports the display is not running (hello/display_state
    // stopped): the parent can swap the stage for its asleep view at once
    // instead of leaving the player's "not running" text up until the
    // next watch poll lands.
    onStopped?: () => void;
    // No WebCodecs and no MSE: the caller swaps to the noVNC fallback page.
    onUnsupported?: (vncURL: string) => void;
    // The H.264 channel keeps failing: the handshake never completed, or the
    // encoder never sends a frame. The noVNC page rides the SAME handoff
    // token, so it only helps when the desktop itself is answering — the
    // caller decides, and a refusal leaves this player retrying.
    onStreamFailed?: (vncURL: string) => void;
    // A stream that opens but never paints is reported after this many
    // milliseconds. The noVNC page is not always an answer (an android
    // device has none), so the caller decides how long it waits for the
    // first picture. Zero keeps the old behaviour: only the handshake
    // failures count.
    silentFallbackMs?: number;
};

type Badge = { text: string; cls: string };

export function DesktopBotH264Player({ url, streamWidth, onHello, onDisconnect, onFrame, onStopped, onUnsupported, onStreamFailed, silentFallbackMs = 0 }: Props) {
    const surfaceRef = useRef<HTMLCanvasElement | HTMLVideoElement | null>(null);
    const [statusText, setStatusText] = useState('连接中…');
    const [badge, setBadge] = useState<Badge>({ text: '连接中…', cls: '' });
    const renegotiateRef = useRef<(w: number) => void>(() => undefined);
    const disconnectRef = useRef(onDisconnect);
    disconnectRef.current = onDisconnect;
    // The picture callback runs on every painted frame, so it lives in a ref
    // like the others: a new identity must not restart the effect.
    const paintedRef = useRef(onFrame);
    paintedRef.current = onFrame;
    const unsupportedRef = useRef(onUnsupported);
    unsupportedRef.current = onUnsupported;
    const streamFailedRef = useRef(onStreamFailed);
    streamFailedRef.current = onStreamFailed;
    const helloRef = useRef(onHello);
    helloRef.current = onHello;
    const stoppedCbRef = useRef(onStopped);
    stoppedCbRef.current = onStopped;

    const params = useMemo(() => h264PageParams(url), [url]);
    const hasWC = typeof VideoDecoder !== 'undefined' && typeof EncodedVideoChunk !== 'undefined';
    const hasMSE = typeof MediaSource !== 'undefined' && MediaSource.isTypeSupported('video/mp4; codecs="avc1.42E029"');
    const [preferMSE, setPreferMSE] = useState<boolean | null>(() => {
        const fn = (window as unknown as { go?: { main?: { App?: { DesktopH264PreferMSE?: () => Promise<boolean> } } } })?.go?.main?.App?.DesktopH264PreferMSE;
        return typeof fn === 'function' ? null : false;
    });
    useEffect(() => {
        const fn = (window as unknown as { go?: { main?: { App?: { DesktopH264PreferMSE?: () => Promise<boolean> } } } })?.go?.main?.App?.DesktopH264PreferMSE;
        if (typeof fn !== 'function') return;
        let cancelled = false;
        void Promise.resolve(fn()).then(prefer => {
            if (!cancelled) setPreferMSE(prefer === true);
        }).catch(() => {
            if (!cancelled) setPreferMSE(false);
        });
        return () => { cancelled = true; };
    }, []);
    // ?mse=1 opts out of the canvas/WebCodecs path. RDP (preferMSE) no longer
    // forces MSE: hardware-decoded VideoFrames and <video> both composite
    // black under RDP, so the canvas path below decodes in software instead.
    const useMSE = hasMSE && (params.mse || !hasWC);

    useEffect(() => {
        if (preferMSE === null) return;
        if (!hasWC && !hasMSE) {
            try {
                void Promise.resolve(LogFrontendDiagnostic({ tag: 'desktop-h264', ev: 'fallback', reason: 'no-decoder' })).catch(() => undefined);
            } catch { /* diagnostics never block playback */ }
            if (unsupportedRef.current) unsupportedRef.current(params.vnc);
            return;
        }
        const wantInput = params.wantInput;
        const surface = surfaceRef.current as HTMLElement | null;
        if (!surface) return;

        let ws: WebSocket | null = null;
        let decoder: VideoDecoder | null = null;
        let needKey = true;
        let lastKeyReq = 0;
        let fails = 0;
        let gotFrame = false;
        let lastRender = 0;
        let connectAt = performance.now();
        // attemptAt is the start of the whole attempt, not of one socket.
        let attemptAt = performance.now();
        // silentReported keeps the "never painted" report to one per mount.
        let silentReported = false;
        let streamStopped = false;
        let renegotiating = false;
        let closed = false;
        // This socket reached the server. A handshake that never completed is
        // a dead channel: the noVNC page rides the same token and would
        // answer 502 too, so it must not be the fallback.
        let opened = false;
        // everOpened says a socket reached the server at least once since
        // the attempt started. A reconnect resets opened, and the silence
        // of the whole attempt is what matters.
        let everOpened = false;
        let streamW = params.w;
        let seq = Math.floor(Math.random() * 1e6);
        let pending: Array<Record<string, unknown>> = [];
        let flushQueued = false;
        let inputOn = false;
        let lease = '';
        const held = new Set<string>();
        let pasteHold: { code: string; timer: number } | null = null;
        const wheelAcc = [0, 0];
        let ms: MediaSource | null = null;
        let sb: SourceBuffer | null = null;
        let mq: ArrayBuffer[] = [];
        let msReady = false;
        let dumpedFirst = false;
        let pixelChecked = false;

        // A black panel tells us nothing; these reach maclaw.log so a dead
        // stream shows WHICH leg failed — connect refused, handshake closed,
        // or frames simply never arrived on an open socket.
        const diag = (ev: string, fields?: Record<string, unknown>) => {
            try {
                void Promise.resolve(LogFrontendDiagnostic(Object.assign({ tag: 'desktop-h264', ev }, fields))).catch(() => undefined);
            } catch { /* diagnostics never block playback */ }
        };
        const status = (text: string) => setStatusText(text);
        const markRender = () => {
            if (!gotFrame) diag('frame', { mse: useMSE });
            gotFrame = true;
            fails = 0;
            lastRender = performance.now();
            status('');
            paintedRef.current?.();
        };
        const send = (type: string, payload?: Record<string, unknown>) => {
            if (ws && ws.readyState === 1) ws.send(JSON.stringify(Object.assign({ type }, payload)));
        };
        const requestKey = (reason: string) => {
            const n = performance.now();
            if (n - lastKeyReq < 500) return;
            lastKeyReq = n;
            send('request_keyframe', { reason });
        };
        const show = () => {
            if (!ws || ws.readyState !== 1) setBadge({ text: '连接中…', cls: '' });
            else if (lease === 'you') setBadge({ text: '你在控制', cls: 'you' });
            else if (lease === 'bot') setBadge({ text: 'Bot 正在操作', cls: 'bot' });
            else if (lease === 'human') setBadge({ text: '其他人在控制', cls: '' });
            else setBadge({ text: inputOn ? '可以操作' : '仅观看', cls: '' });
        };

        const video = surface as HTMLVideoElement;
        const canvas = surface as HTMLCanvasElement;
        const ctx = useMSE ? null : canvas.getContext('2d');

        const resetDecoder = () => {
            try { if (decoder && decoder.state !== 'closed') decoder.close(); } catch { /* decoder already gone */ }
            decoder = null;
            needKey = true;
        };
        const onVideo = (buf: ArrayBuffer) => {
            const { h, data } = h264VideoMessage(buf);
            if (!decoder || decoder.state === 'closed') {
                if (!h.key) { requestKey('missing_key'); return; }
                decoder = new VideoDecoder({
                    output: (f) => {
                        try {
                            if (canvas.width !== f.displayWidth) canvas.width = f.displayWidth;
                            if (canvas.height !== f.displayHeight) canvas.height = f.displayHeight;
                            ctx?.drawImage(f, 0, 0);
                            markRender();
                            if (!pixelChecked && ctx) {
                                pixelChecked = true;
                                try {
                                    const px = ctx.getImageData(0, 0, Math.min(canvas.width, 64), Math.min(canvas.height, 64)).data;
                                    let maxv = 0;
                                    for (let i = 0; i < px.length; i += 4) { const v = Math.max(px[i], px[i + 1], px[i + 2]); if (v > maxv) maxv = v; }
                                    diag('frame-pixels', { max: maxv, w: f.displayWidth, h: f.displayHeight });
                                } catch (err) { diag('frame-pixels-fail', { err: String(err) }); }
                            }
                        } finally { window.setTimeout(() => f.close(), 30); }
                    },
                    error: () => { resetDecoder(); requestKey('decoder_error'); },
                });
                decoder.configure({
                    codec: h.codec || 'avc1.42C029', optimizeForLatency: true,
                    // RDP: hardware H.264 decode yields black VideoFrames;
                    // software output rasterizes correctly through drawImage.
                    hardwareAcceleration: preferMSE === true ? 'prefer-software' : 'no-preference',
                });
                needKey = true;
            }
            if (needKey && !h.key) { requestKey('missing_key'); return; }
            if (decoder.decodeQueueSize > 4 && !h.key) { needKey = true; requestKey('decoder_busy'); return; }
            if (h.key) needKey = false;
            try {
                decoder.decode(new EncodedVideoChunk({ type: h.key ? 'key' : 'delta', timestamp: h.ts || 0, data }));
            } catch { resetDecoder(); requestKey('decoder_error'); return; }
            send('frame_ack', { seq: h.seq });
        };
        const pump = () => {
            if (!sb || sb.updating || !mq.length) return;
            sb.appendBuffer(mq.shift() as BufferSource);
            const b = sb.buffered;
            if (b.length && video.currentTime < b.end(0) - 0.3) video.currentTime = b.end(0) - 0.05;
            if (b.length && b.end(0) - b.start(0) > 30 && !sb.updating) {
                try { sb.remove(b.start(0), b.end(0) - 10); } catch { /* range may still be appending */ }
            }
        };
        const setupMSE = () => {
            ms = new MediaSource();
            video.src = URL.createObjectURL(ms);
            video.addEventListener('error', () => diag('mse-video-error', { code: video.error ? video.error.code : 0 }));
            ms.addEventListener('sourceopen', () => {
                diag('mse-open');
                try {
                    sb = ms!.addSourceBuffer('video/mp4; codecs="avc1.42E029"');
                    sb.mode = 'sequence';
                    sb.addEventListener('updateend', pump);
                    sb.addEventListener('error', () => diag('mse-sb-error'));
                    msReady = true;
                } catch (err) {
                    diag('mse-buffer-fail', { err: String(err) });
                }
            });
        };

        const releaseLocal = () => { held.clear(); if (pasteHold) { clearTimeout(pasteHold.timer); pasteHold = null; } };
        const queue = (ev: Record<string, unknown>) => {
            if (!inputOn) return;
            const last = pending[pending.length - 1];
            if (ev.t === 'move' && last && last.t === 'move') pending[pending.length - 1] = ev;
            else pending.push(ev);
            if (!flushQueued) { flushQueued = true; queueMicrotask(() => { flushQueued = false; if (pending.length) { send('input', { seq, events: pending }); seq += 1; pending = []; } }); }
        };
        const point = (e: { clientX: number; clientY: number }) => {
            const r = surface.getBoundingClientRect();
            const vw = useMSE ? video.videoWidth : canvas.width || 1;
            const vh = useMSE ? video.videoHeight : canvas.height || 1;
            return h264SurfacePoint(r, vw, vh, e.clientX, e.clientY);
        };

        const connect = () => {
            if (closed) return;
            connectAt = performance.now();
            gotFrame = false;
            streamStopped = false;
            // A page URL the parser rejects leaves connect() throwing inside
            // the effect; surface it as a player failure instead.
            let sockURL: string;
            try {
                sockURL = h264SocketURL(url, useMSE, wantInput, streamW || undefined);
            } catch {
                diag('fallback', { reason: 'bad-url' });
                if (unsupportedRef.current && params.vnc) { unsupportedRef.current(params.vnc); return; }
                status('桌面视频流异常，正在重连\n桌面本身可能仍在运行');
                return;
            }
            diag('connect', { mse: useMSE, rdp: preferMSE === true, input: wantInput, w: streamW, path: (() => { try { return new URL(sockURL).pathname.replace(/[0-9a-f]{16,}/g, '<t>'); } catch { return ''; } })() });
            opened = false;
            const sock = new WebSocket(sockURL);
            ws = sock;
            sock.binaryType = 'arraybuffer';
            sock.onopen = () => { opened = true; everOpened = true; diag('open'); };
            show();
            sock.onmessage = (e) => {
                if (typeof e.data === 'string') { control(JSON.parse(e.data)); return; }
                if (!useMSE) { onVideo(e.data as ArrayBuffer); return; }
                if (!dumpedFirst) {
                    dumpedFirst = true;
                    const head = new Uint8Array(e.data as ArrayBuffer, 0, Math.min(12, (e.data as ArrayBuffer).byteLength));
                    diag('mse-first-bytes', { hex: Array.from(head).map((x) => x.toString(16).padStart(2, '0')).join('') });
                }
                if (mq.length >= 8) {
                    mq = [];
                    diag('mse-mq-close', { msReady, updating: sb ? sb.updating : null });
                    try { sock.close(); } catch { /* already closing */ }
                    return;
                }
                mq.push(e.data as ArrayBuffer);
                if (msReady) pump();
            };
            sock.onclose = (e?: CloseEvent) => {
                if (ws === sock) ws = null;
                mq = [];
                // code 1006 = the upgrade never completed (proxy/auth
                // rejection); 1000/1001 = the server accepted then hung up.
                const hadOpen = opened;
                // A renegotiation closes the socket on purpose and opens the
                // next one in a moment: the channel never went away, so it is
                // not a disconnect. Reporting it as one makes the parent
                // treat a live picture as a dead frame.
                const wasRenegotiating = renegotiating;
                diag('close', { fails, gotFrame, stopped: streamStopped, reneg: renegotiating, closed, opened: hadOpen, code: e ? e.code : 0, clean: e ? e.wasClean : false });
                if (!wasRenegotiating) disconnectRef.current?.();
                resetDecoder();
                releaseLocal();
                show();
                if (closed) return;
                if (streamStopped) { status('桌面画面未运行（可能正在休眠）\n桌面任务本身可能仍在继续'); window.setTimeout(connect, 5000); return; }
                if (renegotiating) { renegotiating = false; window.setTimeout(connect, 80); return; }
                fails += 1;
                // Give transient rejections room: under RDP the vnc fallback
                // is a guaranteed-black surface, so trading away h264 after
                // only three fast closes is strictly worse than retrying.
                if (!gotFrame && fails >= 8) {
                    diag('fallback', { reason: 'fails', fails });
                    // The noVNC page rides the same handoff token: a desktop
                    // that is not answering answers 502 there as well. The
                    // caller decides; when it declines, the retry below
                    // keeps this stream alive for the channel to come back.
                    if (streamFailedRef.current) streamFailedRef.current(params.vnc);
                    else if (params.vnc && unsupportedRef.current) unsupportedRef.current(params.vnc);
                    status(hadOpen ? '桌面视频流异常，正在重连\n桌面本身可能仍在运行' : '桌面通道不可用，正在重连…\n通道恢复后会自动续上');
                } else {
                    status(hadOpen ? (gotFrame ? '视频连接中断，正在重连…' : '正在等待桌面画面…') : '桌面通道不可用，正在重连…\n通道恢复后会自动续上');
                }
                window.setTimeout(connect, Math.min(5000, 500 * fails));
            };
        };
        const noteStopped = () => {
            if (!streamStopped) stoppedCbRef.current?.();
            streamStopped = true;
            status('桌面画面未运行（可能正在休眠）\n桌面任务本身可能仍在继续');
            try { ws?.close(); } catch { /* already closing */ }
        };
        const control = (m: { type?: string; input?: boolean; display_state?: string; state?: string; holder?: string; text?: string; image_base64?: string; name?: string; path?: string; code?: string; expected?: number; width?: number; height?: number; device_width?: number; device_height?: number; device_name?: string }) => {
            if (m.type === 'hello') {
                helloRef.current?.({
                    width: m.width || 0,
                    height: m.height || 0,
                    deviceWidth: m.device_width || 0,
                    deviceHeight: m.device_height || 0,
                    deviceName: m.device_name || '',
                });
                inputOn = wantInput && !!m.input;
                if (m.display_state && m.display_state !== 'running') noteStopped();
                show();
            } else if (m.type === 'display_state') {
                if (m.state && m.state !== 'running') noteStopped();
            } else if (m.type === 'lease') {
                const was = lease;
                lease = m.holder || '';
                inputOn = wantInput && !!m.input;
                if (was === 'you' && lease !== 'you') releaseLocal();
                show();
            } else if (m.type === 'clipboard' && typeof m.image_base64 === 'string' && m.image_base64) {
                if (m.image_base64.length > 1024 * 1024 * 2) return;
                try {
                    const bin = atob(m.image_base64);
                    if (bin.length < 24 || bin.charCodeAt(0) !== 0x89 || bin.slice(1, 8) !== 'PNG\r\n\x1a\n' || bin.slice(12, 16) !== 'IHDR') return;
                    const bytes = new Uint8Array(bin.length);
                    for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
                    const blob = new Blob([bytes], { type: 'image/png' });
                    const item = new ClipboardItem({ 'image/png': blob });
                    if (navigator.clipboard?.write) navigator.clipboard.write([item]).catch(() => undefined);
                } catch { /* malformed base64 is not a clipboard write */ }
            } else if (m.type === 'clipboard' && typeof m.text === 'string') {
                if (navigator.clipboard?.writeText) navigator.clipboard.writeText(m.text).catch(() => undefined);
            } else if (m.type === 'file_saved') {
                const saved = typeof m.name === 'string' && m.name ? m.name : (typeof m.path === 'string' ? m.path : '');
                if (saved) status('已放入桌面：' + saved);
            } else if (m.type === 'input_error' && m.code === 'sequence_gap' && typeof m.expected === 'number') {
                seq = m.expected;
            }
        };

        renegotiateRef.current = (w: number) => {
            const width = Math.round(w || 0);
            if (width < 320 || width > 3840 || streamStopped || closed) return;
            const next = width - (width % 2);
            if (streamW === next) return;
            streamW = next;
            if (!ws) { connect(); return; }
            // readyState >= CLOSING: the onclose reconnect already scheduled
            // picks up the new width — closing again would be a no-op anyway.
            if (ws.readyState >= 2) return;
            renegotiating = true;
            try { ws.close(); } catch { /* already closing */ }
        };

        // ---- input
        const onPointerDown = (e: PointerEvent) => {
            if (!inputOn) return;
            surface.focus();
            try { surface.setPointerCapture(e.pointerId); } catch { /* capture may be unavailable */ }
            const b = H264_BUTTONS[e.button];
            if (b) queue(Object.assign({ t: 'down', b }, point(e)));
            e.preventDefault();
        };
        const onPointerMove = (e: PointerEvent) => {
            if (inputOn) queue(Object.assign({ t: 'move' }, point(e)));
        };
        const onPointerUp = (e: PointerEvent) => {
            if (!inputOn) return;
            const b = H264_BUTTONS[e.button];
            if (b) queue(Object.assign({ t: 'up', b }, point(e)));
            e.preventDefault();
        };
        const onContextMenu = (e: Event) => e.preventDefault();
        const onWheel = (e: WheelEvent) => {
            if (!inputOn) return;
            e.preventDefault();
            const k = e.deltaMode === 1 ? 33 : e.deltaMode === 2 ? 400 : 1;
            wheelAcc[0] += e.deltaX * k;
            wheelAcc[1] += e.deltaY * k;
            const dx = Math.trunc(wheelAcc[0] / 100);
            const dy = Math.trunc(wheelAcc[1] / 100);
            if (dx || dy) {
                wheelAcc[0] -= dx * 100;
                wheelAcc[1] -= dy * 100;
                queue(Object.assign({ t: 'wheel', dx, dy }, point(e)));
            }
        };
        const onKeyDown = (e: KeyboardEvent) => {
            if (!inputOn) return;
            const code = h264MapCode(e.code, H264_IS_MAC);
            if (!code) return;
            if ((e.ctrlKey || e.metaKey) && e.code === 'KeyV') {
                held.add(code);
                pasteHold = { code, timer: window.setTimeout(() => { if (pasteHold) { pasteHold = null; queue({ t: 'key', code, down: true }); } }, 300) };
                return;
            }
            e.preventDefault();
            held.add(code);
            queue({ t: 'key', code, down: true });
        };
        const onKeyUp = (e: KeyboardEvent) => {
            if (!inputOn) return;
            const code = h264MapCode(e.code, H264_IS_MAC);
            if (!code) return;
            e.preventDefault();
            if (pasteHold && pasteHold.code === code) { clearTimeout(pasteHold.timer); pasteHold = null; queue({ t: 'key', code, down: true }); }
            held.delete(code);
            queue({ t: 'key', code, down: false });
            if ((e.ctrlKey || e.metaKey || code.startsWith('Control')) && (e.code === 'KeyC' || e.code === 'KeyX')) window.setTimeout(() => send('clipboard_get'), 250);
        };
        const readFileB64 = (file: File, done: (b: string) => void, limit = 1024 * 1024) => {
            if (file && file.size > limit) { done(''); return; }
            const reader = new FileReader();
            reader.onload = () => { const s = String(reader.result || ''); done(s.slice(s.indexOf(',') + 1)); };
            reader.onerror = () => done('');
            reader.readAsDataURL(file);
        };
        const onPaste = (e: ClipboardEvent) => {
            if (!inputOn) return;
            e.preventDefault();
            const items = (e.clipboardData && e.clipboardData.items) || [];
            let image: File | null = null;
            for (let i = 0; i < items.length; i++) {
                if (items[i].type === 'image/png') { image = items[i].getAsFile(); break; }
            }
            if (image) {
                if (image.size > 1024 * 1024) return;
                readFileB64(image, (b) => { if (b) send('clipboard_set', { image_base64: b }); });
            }
            else {
                const text = (e.clipboardData && e.clipboardData.getData('text/plain')) || '';
                if (text) send('clipboard_set', { text });
            }
            if (pasteHold) { clearTimeout(pasteHold.timer); const code = pasteHold.code; pasteHold = null; queue({ t: 'key', code, down: true }); }
        };
        const onDragOver = (e: DragEvent) => { if (inputOn) e.preventDefault(); };
        const onDrop = (e: DragEvent) => {
            if (!inputOn) return;
            e.preventDefault();
            const files = (e.dataTransfer && e.dataTransfer.files) || [];
            for (let i = 0; i < files.length && i < 8; i++) {
                const file = files[i];
                // Same ceiling as the supervisor (H264_DROP_MAX). A larger
                // file is not read at all, so it never becomes one base64 string.
                if (!file || file.size <= 0 || file.size > 8 * 1024 * 1024) continue;
                const name = h264DropName(file.name);
                if (!name) continue;
                readFileB64(file, (b) => { if (b) send('file_drop', { name, data_base64: b }); }, 8 * 1024 * 1024);
            }
        };
        const onBlur = () => { if (held.size || pasteHold) { releaseLocal(); queue({ t: 'release' }); } };

        surface.addEventListener('pointerdown', onPointerDown);
        surface.addEventListener('pointermove', onPointerMove);
        surface.addEventListener('pointerup', onPointerUp);
        surface.addEventListener('contextmenu', onContextMenu);
        surface.addEventListener('wheel', onWheel, { passive: false });
        // Keys live on the focused surface, not window — inside the app
        // document a window-level handler would eat the app's own shortcuts.
        surface.addEventListener('keydown', onKeyDown);
        surface.addEventListener('keyup', onKeyUp);
        surface.addEventListener('paste', onPaste);
        surface.addEventListener('dragover', onDragOver);
        surface.addEventListener('drop', onDrop);
        window.addEventListener('blur', onBlur);

        const watchTimer = window.setInterval(() => {
            // A socket that opened but never painted is a silent stream.
            // The clock runs from the first attempt, not from the last
            // reconnect: a stream that keeps reconnecting without a
            // picture would otherwise reset its own deadline forever.
            if (silentFallbackMs > 0 && everOpened && !gotFrame && !silentReported
                && performance.now() - attemptAt > silentFallbackMs) {
                silentReported = true;
                diag('fallback', { reason: 'silent', ms: silentFallbackMs });
                streamFailedRef.current?.(params.vnc);
            }
            if (!ws || ws.readyState !== 1) return;
            const idle = performance.now() - (gotFrame ? lastRender : connectAt);
            if (idle > 1800) requestKey('stalled');
            if (idle > 6000) { try { ws.close(); } catch { /* already closing */ } }
        }, 1000);

        if (useMSE) {
            setupMSE();
            video.addEventListener('playing', markRender);
            video.addEventListener('timeupdate', markRender);
        }
        if (wantInput) surface.focus();
        connect();
        // The sound card is a separate token-checked stream on the same gate.
        // A browser only starts audio after a gesture, so the first click on
        // the desktop retries playback; a gate without /audio just stays quiet.
        const audioURL = h264AudioURL(url);
        const audio = audioURL ? new Audio(audioURL) : null;
        const resumeAudio = () => { try { const played = audio?.play(); if (played && typeof played.catch === 'function') played.catch(() => undefined); } catch { /* jsdom and a missing /audio both stay quiet */ } };
        if (audio) {
            audio.autoplay = true;
            resumeAudio();
            surface.addEventListener('pointerdown', resumeAudio);
        }

        return () => {
            closed = true;
            if (audio) {
                audio.pause();
                audio.removeAttribute('src');
                try { audio.load(); } catch { /* already torn down */ }
                surface.removeEventListener('pointerdown', resumeAudio);
            }
            renegotiateRef.current = () => undefined;
            window.clearInterval(watchTimer);
            surface.removeEventListener('pointerdown', onPointerDown);
            surface.removeEventListener('pointermove', onPointerMove);
            surface.removeEventListener('pointerup', onPointerUp);
            surface.removeEventListener('contextmenu', onContextMenu);
            surface.removeEventListener('wheel', onWheel);
            surface.removeEventListener('keydown', onKeyDown);
            surface.removeEventListener('keyup', onKeyUp);
            surface.removeEventListener('paste', onPaste);
            surface.removeEventListener('dragover', onDragOver);
            surface.removeEventListener('drop', onDrop);
            window.removeEventListener('blur', onBlur);
            video.removeEventListener('playing', markRender);
            video.removeEventListener('timeupdate', markRender);
            try { ws?.close(); } catch { /* already closed */ }
            ws = null;
            resetDecoder();
            if (ms) { try { if (ms.readyState === 'open') ms.endOfStream(); } catch { /* already ended */ } ms = null; }
            if (video.src) { try { URL.revokeObjectURL(video.src); } catch { /* ignore */ } }
        };
    }, [url, useMSE, hasWC, hasMSE, preferMSE, params.wantInput, params.vnc, params.w, silentFallbackMs]);

    useEffect(() => {
        renegotiateRef.current(streamWidth);
    }, [streamWidth]);

    const surfaceClass = 'desktop-h264__surface';
    return (
        // The src/data-* attributes mirror the iframe element they replace so
        // the stage's existing diagnostics and tests keep describing the
        // player URL, not the container element.
        <div ref={(el) => { if (el && el.getAttribute('src') !== url) el.setAttribute('src', url); }} className="desktop-h264" data-testid="desktop-bot-handoff" data-input={params.wantInput ? 'live' : 'watch'} data-viewer="h264">
            {useMSE ? (
                <video ref={surfaceRef as React.RefObject<HTMLVideoElement>} className={surfaceClass} autoPlay muted playsInline tabIndex={0} />
            ) : (
                <canvas ref={surfaceRef as React.RefObject<HTMLCanvasElement>} className={surfaceClass} tabIndex={0} />
            )}
            {statusText ? <div className="desktop-h264__status">{statusText}</div> : null}
            <div className={'desktop-h264__badge' + (badge.cls ? ' is-' + badge.cls : '')}>{badge.text}</div>
        </div>
    );
}
