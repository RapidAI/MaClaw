import { useEffect, useMemo, useRef, useState } from 'react';
import { LogFrontendDiagnostic } from '../../../wailsjs/go/main/App';
import './DesktopBotH264Player.css';
import {
    connectMRDP3WebRTC,
    connectMRDP3WebRTCInband,
    MRDP3InbandSignalMessage,
    MRDP3WebRTCHandle,
    MRDP3WebRTCInbandSession,
} from './mrdp3WebRTC';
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
    h264WheelAccumulate,
    h264WheelFold,
    mrdpCursorCSS,
    mrdpIsHelloAck,
    mrdpSocketURL,
    mrdpTextCommitPayload,
} from './desktopH264';
import {
    MRDP3_CODEC_AV1,
    MRDP3_CODEC_HEVC,
    MRDP3_INPUT_DOWN,
    MRDP3_INPUT_FLAG_KEYDOWN,
    MRDP3_INPUT_KEY,
    MRDP3_INPUT_MOVE,
    MRDP3_INPUT_UP,
    MRDP3_INPUT_WHEEL,
    MRDP3_MSG_AUDIO_OPUS,
    MRDP3_MSG_CONTROL_JSON,
    MRDP3_MSG_CURSOR_POS,
    MRDP3_MSG_CURSOR_SHAPE,
    MRDP3_MSG_POLISH_RECT,
    MRDP3_MSG_VIDEO_CHUNK,
    MRDP3ChunkReassembler,
    decodeMRDP3CursorPos,
    decodeMRDP3CursorShape,
    decodeMRDP3Frame,
    decodeMRDP3PolishRect,
    encodeMRDP3ControlJSON,
    encodeMRDP3FrameAck,
    encodeMRDP3InputBatch,
    encodeMRDP3TextCommit,
    mapCodeToVK,
    probeMRDP3HardwareCodecs,
    shouldApplyPolishRect,
    type MRDP3InputEvent,
} from './mrdp3';

function isMRDP3StreamURL(raw: string): boolean {
    try {
        const u = new URL(raw, window.location.href);
        return u.pathname.endsWith('/mrdp3/stream') || u.searchParams.get('proto') === 'mrdp3';
    } catch {
        return raw.includes('/mrdp3/stream') || raw.includes('proto=mrdp3');
    }
}

export type RemoteMonitorInfo = {
    id: string;
    name: string;
    x: number;
    y: number;
    width: number;
    height: number;
    scale_factor?: number;
    primary?: boolean;
};

function mrdp3SocketURL(raw: string, wantInput: boolean, streamW?: number, displayID?: string): string {
    const u = new URL(raw, window.location.href);
    u.protocol = u.protocol === 'https:' || u.protocol === 'wss:' ? 'wss:' : 'ws:';
    u.searchParams.set('input', wantInput ? '1' : '0');
    u.searchParams.set('proto', 'mrdp3');
    if (streamW && streamW >= 320) u.searchParams.set('w', String(streamW));
    if (displayID && displayID.trim()) u.searchParams.set('display_id', displayID.trim());
    return u.toString();
}

function mrdp3BtnCode(b: unknown): number {
    if (b === 2 || b === 'middle') return 1;
    if (b === 3 || b === 'right') return 2;
    return 0;
}

function mrdp3CodecString(codecID: number): string {
    if (codecID === MRDP3_CODEC_AV1) return 'av01.0.08M.08';
    if (codecID === MRDP3_CODEC_HEVC) return 'hvc1.1.6.L123.B0';
    // High Profile Level 5.1 supports up to 4096x2160 (Level 4.2 rejects 2K/4K on switch).
    return 'avc1.640033';
}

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
    // Wheel lives on this player only when the desktop channel itself
    // injects it. An android picture keeps view_only=1 and injects from the
    // outer box, so this listener must stay off: a non-passive handler here
    // would cancel the panel scroll and start a second gesture the phone
    // path already owns. Omitted means the desktop default, which follows
    // view_only.
    wheelEnabled?: boolean;
    // Live 1Hz stream telemetry (rendered FPS, ping/pong RTT, active transport)
    // for displaying network health in the top status bar.
    onStats?: (stats: { fps: number; rttMs?: number; transport: 'webrtc' | 'ws'; width?: number; height?: number }) => void;
    // Target monitor ID on multi-monitor hosts (changing sends in-band set_display).
    displayId?: string;
    // Reported monitor list from MRDP/3 hello handshake.
    onMonitors?: (monitors: RemoteMonitorInfo[], activeDisplayId: string) => void;
};

type Badge = { text: string; cls: string };

export function DesktopBotH264Player({ url, streamWidth, onHello, onDisconnect, onFrame, onStopped, onUnsupported, onStreamFailed, silentFallbackMs = 0, wheelEnabled = true, onStats, displayId, onMonitors }: Props) {
    const surfaceRef = useRef<HTMLCanvasElement | HTMLVideoElement | null>(null);
    const localCursorRef = useRef<HTMLDivElement | null>(null);
    const [statusText, setStatusText] = useState('连接中…');
    const [badge, setBadge] = useState<Badge>({ text: '连接中…', cls: '' });
    const renegotiateRef = useRef<(w: number) => void>(() => undefined);
    const switchDisplayRef = useRef<(id: string) => void>(() => undefined);
    const displayIdRef = useRef(displayId || '');
    displayIdRef.current = displayId || '';
    const onMonitorsRef = useRef(onMonitors);
    onMonitorsRef.current = onMonitors;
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
    const statsRef = useRef(onStats);
    statsRef.current = onStats;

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

        const isMRDP3 = isMRDP3StreamURL(url) && !useMSE;
        // Reliable ordered TCP WebSocket: disable wall-clock chunk expiration so
        // multi-chunk 1080p/4K IDR keyframes are never artificially dropped by WiFi jitter.
        // Older incomplete entries are pruned on complete keyframe or >=32 cap.
        const mrdp3Reasm = new MRDP3ChunkReassembler(0);
        let lastPaintedVideoSeq = 0;
        let mrdp3CtrlSeq = 1;
        let mrdp3CursorBlobURLs: string[] = [];
        let opusDecoder: AudioDecoder | null = null;
        let opusAudioCtx: AudioContext | null = null;
        let nextOpusTime = 0;

        let ws: WebSocket | null = null;
        let decoder: VideoDecoder | null = null;
        let activeCodec = '';
        let hwDecodeFailed = false;
        let protoMrdp2 = isMRDP3;
        let needKey = true;
        let lastKeyReq = 0;
        let fails = 0;
        let gotFrame = false;
        let lastAlive = performance.now();
        let lastPingSent = 0;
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
        // The socket that owns the queued flush. dropWheel bumps this so a
        // microtask already scheduled cannot send a wheel the reconnect or
        // the lease change just threw away.
        let inputEpoch = 0;
        let inputOn = false;
        // The socket that accepted the last hello. onclose clears it before
        // the next open, so a wheel in that gap cannot cancel the panel
        // scroll even if the listener is still attached. inputOn stays true
        // across that gap: the lease did not change, only the picture died.
        let socketLive = false;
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
        let renderedFrames = 0;
        let lastStatsAt = performance.now();
        let lastRttMs: number | undefined;
        const markRender = () => {
            if (!gotFrame) diag('frame', { mse: useMSE });
            gotFrame = true;
            fails = 0;
            renderedFrames += 1;
            lastAlive = performance.now();
            status('');
            paintedRef.current?.();
        };
        let webrtcHandle: MRDP3WebRTCHandle | null = null;
        let webrtcInband: MRDP3WebRTCInbandSession | null = null;
        let webrtcTriedSession = '';
        let lastSockURL = '';
        const closeWebRTC = () => {
            if (webrtcInband) {
                const ib = webrtcInband;
                webrtcInband = null;
                try { ib.cancel(); } catch { /* ignore */ }
            }
            if (webrtcHandle) {
                const h = webrtcHandle;
                webrtcHandle = null;
                try { h.close(); } catch { /* ignore */ }
            }
            mrdp3Reasm.setTimeoutMS(0);
        };
        const sendMRDP3Raw = (buf: ArrayBuffer) => {
            if (webrtcHandle) {
                try {
                    webrtcHandle.sendCtrl(buf);
                    return;
                } catch {
                    closeWebRTC();
                }
            }
            if (ws && ws.readyState === 1) ws.send(buf);
        };
        const send = (type: string, payload?: Record<string, unknown>) => {
            if (!ws || ws.readyState !== 1) return;
            if (!isMRDP3) {
                ws.send(JSON.stringify(Object.assign({ type }, payload)));
                return;
            }
            if (type === 'input' && Array.isArray(payload?.events)) {
                const evs: MRDP3InputEvent[] = [];
                for (const rawEv of payload!.events as Array<Record<string, unknown>>) {
                    const t = String(rawEv.t || '');
                    const nx = typeof rawEv.x === 'number' ? rawEv.x : 0;
                    const ny = typeof rawEv.y === 'number' ? rawEv.y : 0;
                    if (t === 'move') evs.push({ evType: MRDP3_INPUT_MOVE, nx, ny });
                    else if (t === 'down') evs.push({ evType: MRDP3_INPUT_DOWN, btnOrMod: mrdp3BtnCode(rawEv.b), nx, ny });
                    else if (t === 'up') evs.push({ evType: MRDP3_INPUT_UP, btnOrMod: mrdp3BtnCode(rawEv.b), nx, ny });
                    else if (t === 'wheel') evs.push({ evType: MRDP3_INPUT_WHEEL, nx, ny, dxOrVK: Number(rawEv.dx || 0), dyOrExtra: Number(rawEv.dy || 0) });
                    else if (t === 'key') {
                        const vk = typeof rawEv.vk === 'number' ? rawEv.vk : mapCodeToVK(String(rawEv.code || ''));
                        if (vk > 0) {
                            evs.push({ evType: MRDP3_INPUT_KEY, flags: rawEv.down === false ? 0 : MRDP3_INPUT_FLAG_KEYDOWN, dxOrVK: vk });
                        }
                    }
                }
                if (evs.length > 0) {
                    sendMRDP3Raw(encodeMRDP3InputBatch(mrdp3CtrlSeq++, Math.round(performance.now()), evs));
                }
                return;
            }
            if (type === 'text_commit' && typeof payload?.text_utf8 === 'string') {
                sendMRDP3Raw(encodeMRDP3TextCommit(mrdp3CtrlSeq++, payload.text_utf8));
                return;
            }
            if (type === 'frame_ack') {
                sendMRDP3Raw(encodeMRDP3FrameAck(Number(payload?.seq || 0), Number(payload?.ts || 0)));
                return;
            }
            sendMRDP3Raw(encodeMRDP3ControlJSON(mrdp3CtrlSeq++, Object.assign({ type }, payload)));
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

        let pendingVideoSeqs: number[] = [];
        const resetDecoder = () => {
            try { if (decoder && decoder.state !== 'closed') decoder.close(); } catch { /* decoder already gone */ }
            decoder = null;
            activeCodec = '';
            needKey = true;
            pendingVideoSeqs = [];
        };
        const decodeVideoChunkData = (codec: string, key: boolean, ts: number, frameSeq: number, data: Uint8Array | ArrayBuffer, ackTs?: number) => {
            const hwAccel = (preferMSE === true || hwDecodeFailed) ? 'prefer-software' : 'prefer-hardware';
            if (!decoder || decoder.state === 'closed') {
                if (!key) {
                    if (isMRDP3) send('frame_ack', { seq: frameSeq, ts: ackTs ?? 0 });
                    requestKey('missing_key');
                    return;
                }
                decoder = new VideoDecoder({
                    output: (f) => {
                        try {
                            if (canvas.width !== f.displayWidth) canvas.width = f.displayWidth;
                            if (canvas.height !== f.displayHeight) canvas.height = f.displayHeight;
                            ctx?.drawImage(f, 0, 0);
                            const paintedSeq = pendingVideoSeqs.shift() ?? 0;
                            if (paintedSeq > lastPaintedVideoSeq) lastPaintedVideoSeq = paintedSeq;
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
                        } finally { f.close(); }
                    },
                    error: (err) => {
                        diag('decoder-error', { codec, hwAccel, err: String(err) });
                        if (hwAccel === 'prefer-hardware') hwDecodeFailed = true;
                        resetDecoder();
                        requestKey('decoder_error');
                    },
                });
                try {
                    decoder.configure({ codec, optimizeForLatency: true, hardwareAcceleration: hwAccel });
                } catch (err) {
                    diag('decoder-cfg-error', { codec, hwAccel, err: String(err) });
                    if (hwAccel === 'prefer-hardware') hwDecodeFailed = true;
                    resetDecoder();
                    requestKey('decoder_error');
                    return;
                }
                activeCodec = codec;
                needKey = true;
            } else if (key && codec !== activeCodec) {
                try {
                    decoder.configure({ codec, optimizeForLatency: true, hardwareAcceleration: hwAccel });
                    activeCodec = codec;
                } catch (err) {
                    diag('decoder-cfg-error', { codec, hwAccel, err: String(err) });
                    if (hwAccel === 'prefer-hardware') hwDecodeFailed = true;
                    resetDecoder();
                    requestKey('decoder_error');
                    return;
                }
            }
            if (needKey && !key) {
                // Always ack received MRDP/3 frames so a dropped keyframe never
                // drives server inflight>=cap and stalls the video pipeline.
                if (isMRDP3) send('frame_ack', { seq: frameSeq, ts: ackTs ?? 0 });
                requestKey('missing_key');
                return;
            }
            if (decoder.decodeQueueSize > 4 && !key) {
                if (isMRDP3) send('frame_ack', { seq: frameSeq, ts: ackTs ?? 0 });
                needKey = true;
                requestKey('decoder_busy');
                return;
            }
            if (key) needKey = false;
            pendingVideoSeqs.push(frameSeq);
            if (pendingVideoSeqs.length > 32) pendingVideoSeqs.splice(0, pendingVideoSeqs.length - 32);
            try {
                decoder.decode(new EncodedVideoChunk({ type: key ? 'key' : 'delta', timestamp: ts || 0, data }));
            } catch {
                if (isMRDP3) send('frame_ack', { seq: frameSeq, ts: ackTs ?? 0 });
                resetDecoder();
                requestKey('decoder_error');
                return;
            }
            send('frame_ack', { seq: frameSeq, ts: ackTs ?? 0 });
        };
        const onVideo = (buf: ArrayBuffer) => {
            const { h, data } = h264VideoMessage(buf);
            decodeVideoChunkData(h.codec || 'avc1.42C029', !!h.key, h.ts || 0, h.seq ?? 0, data);
        };
        const onMRDP3Binary = (buf: ArrayBuffer) => {
            const frame = decodeMRDP3Frame(buf);
            if (!frame) return;
            const { header, payload } = frame;
            if (header.msgType === MRDP3_MSG_VIDEO_CHUNK) {
                const res = mrdp3Reasm.push(header, payload);
                if (res.needKeyframe) requestKey('chunk_timeout');
                if (res.complete && res.data) {
                    if (res.keyframe) mrdp3Reasm.pruneBefore(header.seq);
                    decodeVideoChunkData(mrdp3CodecString(res.codecID), res.keyframe, res.tsMS * 1000, header.seq, res.data, res.tsMS);
                }
                return;
            }
            if (header.msgType === MRDP3_MSG_POLISH_RECT && ctx) {
                if (!shouldApplyPolishRect(header.aux, lastPaintedVideoSeq)) return;
                const rect = decodeMRDP3PolishRect(payload);
                if (!rect || typeof createImageBitmap !== 'function') return;
                const blob = new Blob([rect.image as BlobPart], { type: 'image/png' });
                const baseSeq = header.aux;
                void createImageBitmap(blob).then((bmp) => {
                    if (!closed && shouldApplyPolishRect(baseSeq, lastPaintedVideoSeq) &&
                        rect.x + rect.w <= canvas.width && rect.y + rect.h <= canvas.height) {
                        ctx.drawImage(bmp, rect.x, rect.y, rect.w, rect.h);
                    }
                    bmp.close();
                }).catch(() => undefined);
                return;
            }
            if (header.msgType === MRDP3_MSG_CURSOR_SHAPE) {
                const cs = decodeMRDP3CursorShape(payload);
                if (!cs) return;
                const blobURL = URL.createObjectURL(new Blob([cs.png as BlobPart], { type: 'image/png' }));
                mrdp3CursorBlobURLs.push(blobURL);
                if (mrdp3CursorBlobURLs.length > 32) {
                    const old = mrdp3CursorBlobURLs.shift();
                    if (old) URL.revokeObjectURL(old);
                }
                surface.style.cursor = `url("${blobURL}") ${cs.hotX} ${cs.hotY}, auto`;
                return;
            }
            if (header.msgType === MRDP3_MSG_CURSOR_POS) {
                const cp = decodeMRDP3CursorPos(payload);
                if (cp) control({ type: 'cursor_pos', x: cp.nx, y: cp.ny, visible: cp.visible });
                return;
            }
            if (header.msgType === MRDP3_MSG_AUDIO_OPUS) {
                if (typeof AudioDecoder === 'undefined' || typeof EncodedAudioChunk === 'undefined' || typeof AudioContext === 'undefined') {
                    return;
                }
                if (!opusAudioCtx) {
                    try {
                        opusAudioCtx = new AudioContext({ sampleRate: 48000 });
                        nextOpusTime = opusAudioCtx.currentTime;
                    } catch {
                        return;
                    }
                }
                if (opusAudioCtx.state === 'suspended') {
                    void opusAudioCtx.resume().catch(() => undefined);
                }
                if (!opusDecoder || opusDecoder.state === 'closed') {
                    try {
                        opusDecoder = new AudioDecoder({
                            output: (ad) => {
                                try {
                                    if (!opusAudioCtx || closed) return;
                                    const buf = opusAudioCtx.createBuffer(ad.numberOfChannels, ad.numberOfFrames, ad.sampleRate);
                                    for (let ch = 0; ch < ad.numberOfChannels; ch++) {
                                        const dst = buf.getChannelData(ch);
                                        ad.copyTo(dst, { planeIndex: ch, format: 'f32-planar' });
                                    }
                                    const src = opusAudioCtx.createBufferSource();
                                    src.buffer = buf;
                                    src.connect(opusAudioCtx.destination);
                                    const now = opusAudioCtx.currentTime;
                                    if (nextOpusTime - now > 0.15) {
                                        nextOpusTime = now + 0.02;
                                    }
                                    const startAt = Math.max(now + 0.02, nextOpusTime);
                                    src.start(startAt);
                                    nextOpusTime = startAt + buf.duration;
                                } catch { /* ignore audio playback glitches */ }
                                finally { ad.close(); }
                            },
                            error: () => {
                                try { opusDecoder?.close(); } catch { /* ignore */ }
                                opusDecoder = null;
                            },
                        });
                        opusDecoder.configure({ codec: 'opus', sampleRate: 48000, numberOfChannels: 2 });
                    } catch {
                        opusDecoder = null;
                        return;
                    }
                }
                if (opusDecoder.decodeQueueSize > 8) {
                    return;
                }
                try {
                    opusDecoder.decode(new EncodedAudioChunk({ type: 'key', timestamp: header.aux * 1000, data: payload }));
                } catch { /* ignore malformed opus packet */ }
                return;
            }
            if (header.msgType === MRDP3_MSG_CONTROL_JSON) {
                try {
                    control(JSON.parse(new TextDecoder().decode(payload)));
                } catch { /* ignore malformed control JSON */ }
            }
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

        // A notch that has not crossed the unit boundary is still a gesture
        // from the session that accepted it. Reconnect and giving control
        // back must not let the next wheel finish that old remainder, and
        // must not flush a wheel that was queued for a socket that is gone.
        const dropWheel = () => {
            inputEpoch += 1;
            wheelAcc[0] = 0;
            wheelAcc[1] = 0;
            if (pending.some(ev => ev.t === 'wheel')) pending = pending.filter(ev => ev.t !== 'wheel');
        };
        const releaseLocal = () => { held.clear(); if (pasteHold) { clearTimeout(pasteHold.timer); pasteHold = null; } dropWheel(); };
        const queue = (ev: Record<string, unknown>) => {
            if (!inputOn) return;
            const last = pending[pending.length - 1];
            // Moves collapse into the latest point. A wheel coast does the
            // same for notches at one point, and stops appending once the
            // flush already holds a second of distinct flicks. Without that
            // cap a trackpad coast grows pending for the whole gesture and
            // the device is still scrolling after the finger stopped.
            if (ev.t === 'move' && last && last.t === 'move') pending[pending.length - 1] = ev;
            else if (ev.t === 'wheel') pending = h264WheelFold(pending, ev);
            else pending.push(ev);
            if (!flushQueued) {
                flushQueued = true;
                const epoch = inputEpoch;
                queueMicrotask(() => {
                    flushQueued = false;
                    // A reconnect or a lease change already dropped this burst.
                    // Sending it would finish a gesture on a socket that is gone.
                    if (epoch !== inputEpoch || !inputOn || !pending.length) return;
                    send('input', { seq, events: pending });
                    seq += 1;
                    pending = [];
                });
            }
        };
        const point = (e: { clientX: number; clientY: number }) => {
            const r = surface.getBoundingClientRect();
            const vw = useMSE ? video.videoWidth : canvas.width || 1;
            const vh = useMSE ? video.videoHeight : canvas.height || 1;
            return h264SurfacePoint(r, vw, vh, e.clientX, e.clientY);
        };

        const connect = () => {
            if (closed) return;
            // The remainder belongs to the socket that accepted the notches.
            // A reconnect opens a new one; carrying the old fraction across
            // would finish a gesture the user made on a picture that is gone.
            dropWheel();
            connectAt = performance.now();
            gotFrame = false;
            streamStopped = false;
            lastPaintedVideoSeq = 0;
            pendingVideoSeqs = [];
            mrdp3Reasm.reset();
            // A page URL the parser rejects leaves connect() throwing inside
            // the effect; surface it as a player failure instead.
            let sockURL: string;
            try {
                sockURL = isMRDP3 ? mrdp3SocketURL(url, wantInput, streamW || undefined, displayIdRef.current) : mrdpSocketURL(url, useMSE, wantInput, streamW || undefined);
            } catch {
                diag('fallback', { reason: 'bad-url' });
                if (unsupportedRef.current && params.vnc) { unsupportedRef.current(params.vnc); return; }
                status('桌面视频流异常，正在重连\n桌面本身可能仍在运行');
                return;
            }
            lastSockURL = sockURL;
            diag('connect', { mse: useMSE, rdp: preferMSE === true, input: wantInput, w: streamW, host: (() => { try { return new URL(sockURL).host; } catch { return ''; } })(), path: (() => { try { return new URL(sockURL).pathname.replace(/[0-9a-f]{16,}/g, '<t>'); } catch { return ''; } })() });
            opened = false;
            const sock = new WebSocket(sockURL);
            ws = sock;
            sock.binaryType = 'arraybuffer';
                sock.onopen = () => {
                opened = true;
                everOpened = true;
                socketLive = true;
                lastAlive = performance.now();
                lastPingSent = 0;
                diag('open');
                if (isMRDP3) {
                    void probeMRDP3HardwareCodecs().then((codecs) => {
                        if (!closed && ws === sock && sock.readyState === 1) {
                            send('client_hello', { codecs, client_is_rdp: preferMSE === true });
                        }
                    }).catch(() => undefined);
                }
                // onclose took the listener off so a wheel in the gap could
                // not start a gesture on a dead picture. The next socket is
                // live, so the same listener has to come back. addEventListener
                // ignores a second add of the same function.
                if (wheelEnabled) surface.addEventListener('wheel', onWheel, { passive: false });
            };
            show();
            sock.onmessage = (e) => {
                lastAlive = performance.now();
                if (typeof e.data === 'string') { control(JSON.parse(e.data)); return; }
                if (isMRDP3) { onMRDP3Binary(e.data as ArrayBuffer); return; }
                if (!useMSE) { onVideo(e.data as ArrayBuffer); return; }
                if (!dumpedFirst) {
                    dumpedFirst = true;
                    const head = new Uint8Array(e.data as ArrayBuffer, 0, Math.min(12, (e.data as ArrayBuffer).byteLength));
                    diag('mse-first-bytes', { hex: Array.from(head).map((x) => x.toString(16).padStart(2, '0')).join('') });
                }
                if (mq.length >= 8) {
                    mq = [];
                    diag('mse-mq-close', { msReady, updating: sb ? sb.updating : null });
                    // close() returns before onclose. A wheel in that gap
                    // must not cancel the panel scroll.
                    socketLive = false;
                    try { sock.close(); } catch { /* already closing */ }
                    return;
                }
                mq.push(e.data as ArrayBuffer);
                if (msReady) pump();
            };
            sock.onclose = (e?: CloseEvent) => {
                if (ws === sock) ws = null;
                // Only the socket that just died. A late close from the
                // previous one must not mark the reconnect as dead.
                if (ws === null) socketLive = false;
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
                closeWebRTC();
                webrtcTriedSession = '';
                resetDecoder();
                releaseLocal();
                // The socket that accepted the burst is gone. A reconnect
                // opens the next one and calls releaseLocal again, but the
                // parent has already been told this picture died. A wheel
                // that lands in that gap must not start a gesture the parent
                // thinks it dropped. Renegotiation is the same socket, so it
                // keeps the listener.
                if (wheelEnabled && !wasRenegotiating) surface.removeEventListener('wheel', onWheel);
                show();
                if (closed) return;
                if (gotFrame) {
                    // A live session dropped (e.g. remote maclaw-rdpd upgraded/restarted):
                    // grant a fresh reconnect window instead of firing the 8s silent
                    // fallback immediately against the original mount timestamp.
                    attemptAt = performance.now();
                    silentReported = false;
                }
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
            // close() returns before onclose. The picture is already gone.
            socketLive = false;
            try { ws?.close(); } catch { /* already closing */ }
        };
        const cursorCache = new Map<string, string>();
        const control = (m: { type?: string; proto?: string; session_id?: string; webrtc_signal?: boolean; webrtc_inband?: boolean; display_id?: string; monitors?: RemoteMonitorInfo[]; sdp?: string; candidate?: string; sdp_mid?: string; sdp_mline_index?: number; input?: boolean; hw?: boolean; encoder?: string; display_state?: string; state?: string; holder?: string; text?: string; image_base64?: string; name?: string; path?: string; code?: string; expected?: number; width?: number; height?: number; device_width?: number; device_height?: number; device_name?: string; cursor_id?: string; hotspot_x?: number; hotspot_y?: number; data_url?: string; visible?: boolean; x?: number; y?: number }) => {
            if (m.type === 'pong') {
                if (lastPingSent > 0) {
                    lastRttMs = Math.max(1, Math.round(performance.now() - lastPingSent));
                }
                return;
            }
            if (m.type === 'webrtc_answer' || m.type === 'webrtc_ice_candidate') {
                webrtcInband?.handleSignal(m as MRDP3InbandSignalMessage);
                return;
            }
            if (m.type === 'hello') {
                protoMrdp2 = isMRDP3 || mrdpIsHelloAck(m);
                diag('hello', { proto: isMRDP3 ? 'mrdp/3' : (protoMrdp2 ? 'mrdp/2' : 'maclaw-h264/1'), w: m.width || 0, h: m.height || 0, hw: m.hw, encoder: m.encoder });
                helloRef.current?.({
                    width: m.width || 0,
                    height: m.height || 0,
                    deviceWidth: m.device_width || 0,
                    deviceHeight: m.device_height || 0,
                    deviceName: m.device_name || '',
                });
                if (Array.isArray(m.monitors) && m.monitors.length > 0) {
                    onMonitorsRef.current?.(m.monitors as RemoteMonitorInfo[], typeof m.display_id === 'string' ? m.display_id : '0');
                }
                if (typeof m.input === 'boolean') inputOn = wantInput && m.input;
                if (m.display_state && m.display_state !== 'running') noteStopped();
                show();
                // Background WebRTC UDP P2P NAT hole-punching upgrade (2.5s timeout -> seamless WS stay).
                // Prefer in-band WS signaling so even Hub-relayed (relay=1) NAT-to-NAT sessions punch UDP P2P.
                if (isMRDP3 && (m.webrtc_inband || m.webrtc_signal) && typeof m.session_id === 'string' && m.session_id && webrtcTriedSession !== m.session_id && typeof RTCPeerConnection === 'function') {
                    const sid = m.session_id;
                    webrtcTriedSession = sid;
                    const iceServers: RTCIceServer[] = [
                        { urls: ['stun:stun.miwifi.com:3478', 'stun:stun.cloudflare.com:3478', 'stun:stun.l.google.com:19302'] },
                    ];
                    const onWebRTCVideo = (buf: ArrayBuffer) => {
                        lastAlive = performance.now();
                        onMRDP3Binary(buf);
                    };
                    const onWebRTCCtrl = (buf: ArrayBuffer) => {
                        lastAlive = performance.now();
                        onMRDP3Binary(buf);
                    };
                    const onWebRTCClose = () => {
                        if (!closed && webrtcHandle) {
                            closeWebRTC();
                            diag('webrtc-fallback-ws', { session: sid });
                        }
                    };
                    const upgradePromise = m.webrtc_inband
                        ? (() => {
                            const ib = connectMRDP3WebRTCInband({
                                sessionID: sid,
                                timeoutMS: 3500,
                                iceServers,
                                sendSignal: (msg) => {
                                    if (!closed && ws && ws.readyState === 1) {
                                        ws.send(encodeMRDP3ControlJSON(mrdp3CtrlSeq++, msg));
                                    }
                                },
                                onVideo: onWebRTCVideo,
                                onCtrl: onWebRTCCtrl,
                                onClose: onWebRTCClose,
                            });
                            webrtcInband = ib;
                            return ib.promise;
                        })()
                        : (lastSockURL ? connectMRDP3WebRTC(lastSockURL, {
                            sessionID: sid,
                            timeoutMS: 2500,
                            iceServers,
                            onVideo: onWebRTCVideo,
                            onCtrl: onWebRTCCtrl,
                            onClose: onWebRTCClose,
                        }) : Promise.reject(new Error('missing_signal_url')));
                    void upgradePromise.then((handle) => {
                        if (closed || !ws || ws.readyState !== 1) {
                            handle.close();
                            return;
                        }
                        webrtcHandle = handle;
                        mrdp3Reasm.setTimeoutMS(80);
                        diag('webrtc-upgraded', { session: sid, inband: !!m.webrtc_inband });
                    }).catch((err) => {
                        if (webrtcInband && !webrtcHandle) webrtcInband = null;
                        diag('webrtc-skipped', { session: sid, inband: !!m.webrtc_inband, err: String(err) });
                    });
                }
            } else if (m.type === 'display_state') {
                if (m.state && m.state !== 'running') noteStopped();
            } else if (m.type === 'lease') {
                const was = lease;
                lease = m.holder || '';
                if (Array.isArray(m.monitors) && m.monitors.length > 0) {
                    onMonitorsRef.current?.(m.monitors as RemoteMonitorInfo[], typeof m.display_id === 'string' ? m.display_id : '0');
                }
                if (typeof m.input === 'boolean') inputOn = wantInput && m.input;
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
            } else if (m.type === 'cursor_shape' && typeof m.cursor_id === 'string' && typeof m.data_url === 'string') {
                cursorCache.set(m.cursor_id, mrdpCursorCSS(m.data_url, m.hotspot_x || 0, m.hotspot_y || 0));
                if (cursorCache.size > 64) {
                    const oldest = cursorCache.keys().next().value;
                    if (oldest !== undefined) cursorCache.delete(oldest);
                }
            } else if (m.type === 'cursor_set') {
                // In operate mode keep the controller's 0ms native OS cursor (or remote shape)
                // instead of hiding it, preventing double cursors and cursor lag.
                if (m.visible === false && !params.wantInput) surface.style.cursor = 'none';
                else if (typeof m.cursor_id === 'string') surface.style.cursor = cursorCache.get(m.cursor_id) || 'auto';
                else surface.style.cursor = 'auto';
            } else if (m.type === 'cursor_pos' && typeof m.x === 'number' && typeof m.y === 'number') {
                const el = localCursorRef.current;
                if (el) {
                    if (params.wantInput || m.visible === false) {
                        el.style.display = 'none';
                    } else {
                        const nx = Math.max(0, Math.min(1, m.x));
                        const ny = Math.max(0, Math.min(1, m.y));
                        const r = surface.getBoundingClientRect();
                        const natW = surface instanceof HTMLVideoElement ? surface.videoWidth : (surface as HTMLCanvasElement).width;
                        const natH = surface instanceof HTMLVideoElement ? surface.videoHeight : (surface as HTMLCanvasElement).height;
                        let px = nx * r.width;
                        let py = ny * r.height;
                        if (r.width > 0 && r.height > 0 && natW > 0 && natH > 0) {
                            const scale = Math.min(r.width / natW, r.height / natH);
                            const drawW = natW * scale;
                            const drawH = natH * scale;
                            const offX = (r.width - drawW) / 2;
                            const offY = (r.height - drawH) / 2;
                            px = offX + nx * drawW;
                            py = offY + ny * drawH;
                        }
                        el.style.display = 'block';
                        el.style.left = `${px}px`;
                        el.style.top = `${py}px`;
                    }
                }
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
            // Reset the silent-fallback deadline so switching resolution (e.g.
            // 1080p -> 2K/4K) gets a fresh window instead of firing immediately
            // against the original mount timestamp and dropping back to JPEG.
            attemptAt = performance.now();
            silentReported = false;
            // Seamless in-band resolution switch for mrdp/2: keeps the WebSocket
            // open and the previous frame visible on canvas until the new keyframe
            // paints (zero black screen, zero reconnect flash).
            if (protoMrdp2 && !useMSE && ws && ws.readyState === 1) {
                send('set_resolution', { width: next });
                return;
            }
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
            // The parent owns this wheel. Do not cancel the panel scroll
            // and do not queue a notch the desktop channel will not send.
            if (!wheelEnabled) return;
            // inputOn survives the close: the lease did not change. The
            // picture did. A wheel on a dead socket must leave the panel
            // scroll alone, and must not start a notch the next handshake
            // would send.
            // readyState CLOSING is the gap close() leaves before onclose.
            // socketLive is cleared by our own close, but a server close can
            // reach the listener first. Either one means the picture is gone.
            if (!inputOn || !socketLive || (ws != null && ws.readyState >= 2)) return;
            e.preventDefault();
            // CSS pixels, same space as the surface box. Do not scale by
            // devicePixelRatio. Page mode uses that box so one page crosses
            // the picture on screen, not a fixed 400.
            const box = surface.getBoundingClientRect();
            const next = h264WheelAccumulate(wheelAcc[0], wheelAcc[1], e.deltaX, e.deltaY, e.deltaMode, { w: box.width, h: box.height });
            wheelAcc[0] = next.accX;
            wheelAcc[1] = next.accY;
            if (next.dx || next.dy) queue(Object.assign({ t: 'wheel', dx: next.dx, dy: next.dy }, point(e)));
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
        const onCompositionEnd = (e: CompositionEvent) => {
            if (!inputOn) return;
            const payload = mrdpTextCommitPayload(e.data || '');
            if (payload) send('text_commit', payload);
        };
        const onBlur = () => { if (held.size || pasteHold) { releaseLocal(); queue({ t: 'release' }); } };

        surface.addEventListener('pointerdown', onPointerDown);
        surface.addEventListener('pointermove', onPointerMove);
        surface.addEventListener('pointerup', onPointerUp);
        surface.addEventListener('contextmenu', onContextMenu);
        // An android picture injects from the box around this canvas. Binding
        // here too would eat that wheel before the outer listener sees it.
        if (wheelEnabled) surface.addEventListener('wheel', onWheel, { passive: false });
        // Keys live on the focused surface, not window — inside the app
        // document a window-level handler would eat the app's own shortcuts.
        surface.addEventListener('keydown', onKeyDown);
        surface.addEventListener('keyup', onKeyUp);
        surface.addEventListener('compositionend', onCompositionEnd);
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
            const now = performance.now();
            if (!gotFrame) {
                const waitFirst = now - connectAt;
                if (waitFirst > 1800) requestKey('stalled');
                if (waitFirst > 6000) {
                    socketLive = false;
                    try { ws.close(); } catch { /* already closing */ }
                }
                return;
            }
            // Emit 1Hz live FPS / RTT / transport stats for the top status bar.
            const statsDt = now - lastStatsAt;
            if (statsDt >= 900) {
                const fps = Math.round((renderedFrames * 1000) / statsDt);
                renderedFrames = 0;
                lastStatsAt = now;
                const w = surface instanceof HTMLVideoElement ? surface.videoWidth : canvas.width;
                const h = surface instanceof HTMLVideoElement ? surface.videoHeight : canvas.height;
                statsRef.current?.({
                    fps,
                    rttMs: lastRttMs,
                    transport: webrtcHandle ? 'webrtc' : 'ws',
                    width: w > 0 ? w : undefined,
                    height: h > 0 ? h : undefined,
                });
            }
            // After first frame, use control-plane ping/pong for liveness and
            // continuous RTT telemetry so a healthy static desktop never reconnects.
            const sinceAlive = now - lastAlive;
            if ((sinceAlive > 2000 && now - lastPingSent >= 1500) || (now - lastPingSent >= 3000)) {
                lastPingSent = now;
                send('ping');
            }
            if (sinceAlive > 6000) {
                socketLive = false;
                try { ws.close(); } catch { /* already closing */ }
            }
        }, 1000);

        switchDisplayRef.current = (nextID: string) => {
            if (!isMRDP3 || !nextID || closed) return;
            send('set_display', { display_id: nextID });
        };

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
            // close() is asynchronous. A wheel already sitting in a microtask
            // would still see a live socket and finish a gesture on a picture
            // this effect just tore down. Drop it before the socket starts
            // closing. That also retires the rest of the same flush: the
            // epoch no longer matches. Button-up is not invented here; blur
            // and the server still own a press that was already down.
            dropWheel();
            if (audio) {
                audio.pause();
                audio.removeAttribute('src');
                try { audio.load(); } catch { /* already torn down */ }
                surface.removeEventListener('pointerdown', resumeAudio);
            }
            renegotiateRef.current = () => undefined;
            switchDisplayRef.current = () => undefined;
            window.clearInterval(watchTimer);
            surface.removeEventListener('pointerdown', onPointerDown);
            surface.removeEventListener('pointermove', onPointerMove);
            surface.removeEventListener('pointerup', onPointerUp);
            surface.removeEventListener('contextmenu', onContextMenu);
            if (wheelEnabled) surface.removeEventListener('wheel', onWheel);
            surface.removeEventListener('keydown', onKeyDown);
            surface.removeEventListener('keyup', onKeyUp);
            surface.removeEventListener('compositionend', onCompositionEnd);
            surface.removeEventListener('paste', onPaste);
            surface.removeEventListener('dragover', onDragOver);
            surface.removeEventListener('drop', onDrop);
            window.removeEventListener('blur', onBlur);
            video.removeEventListener('playing', markRender);
            video.removeEventListener('timeupdate', markRender);
            // Unmount closes the socket. onclose may run after this effect
            // has returned, and the listener is already gone, but a wheel
            // dispatched in that same turn must not start a notch.
            socketLive = false;
            closeWebRTC();
            try { ws?.close(); } catch { /* already closed */ }
            ws = null;
            resetDecoder();
            try { if (opusDecoder && opusDecoder.state !== 'closed') opusDecoder.close(); } catch { /* ignore */ }
            opusDecoder = null;
            if (opusAudioCtx) { try { void opusAudioCtx.close(); } catch { /* ignore */ } opusAudioCtx = null; }
            for (const u of mrdp3CursorBlobURLs) { try { URL.revokeObjectURL(u); } catch { /* ignore */ } }
            mrdp3CursorBlobURLs = [];
            if (ms) { try { if (ms.readyState === 'open') ms.endOfStream(); } catch { /* already ended */ } ms = null; }
            if (video.src) { try { URL.revokeObjectURL(video.src); } catch { /* ignore */ } }
        };
    }, [url, useMSE, hasWC, hasMSE, preferMSE, params.wantInput, params.vnc, params.w, silentFallbackMs, wheelEnabled]);

    useEffect(() => {
        renegotiateRef.current(streamWidth);
    }, [streamWidth]);

    useEffect(() => {
        if (displayId) {
            switchDisplayRef.current(displayId);
        }
    }, [displayId]);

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
            <div
                ref={localCursorRef}
                data-testid="desktop-h264-local-cursor"
                style={{
                    display: 'none',
                    position: 'absolute',
                    left: 0,
                    top: 0,
                    width: 14,
                    height: 20,
                    pointerEvents: 'none',
                    zIndex: 4,
                    filter: 'drop-shadow(0 1px 2px rgba(0,0,0,0.6))',
                }}
            >
                <svg viewBox="0 0 14 20" width="14" height="20" aria-hidden="true">
                    <path d="M1 1 L1 17 L5 13 L8 19 L10.2 18 L7.3 12 L12.5 12 Z" fill="#fff" stroke="#000" strokeWidth="1.2" strokeLinejoin="round" />
                </svg>
            </div>
            {statusText ? <div className="desktop-h264__status">{statusText}</div> : null}
            {!statusText && badge.text ? (
                <div className={'desktop-h264__badge' + (badge.cls ? ' is-' + badge.cls : '')}>{badge.text}</div>
            ) : null}
        </div>
    );
}
