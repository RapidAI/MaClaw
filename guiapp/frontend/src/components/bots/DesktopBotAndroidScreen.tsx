import { useEffect, useRef, useState } from 'react';
import { DesktopBotAndroidInput, DesktopBotDesktopFrame, DesktopBotIOSSimulatorFrame, DesktopBotIOSSimulatorInput } from '../../../wailsjs/go/main/App';

// DesktopBotAndroidScreen is the 电脑-tab viewer of a phone or tablet bot.
// A redroid container has no browser page to stream (no noVNC, no h264), so
// the picture is a medium JPEG polled from Hub's frame route — about one
// frame per poll, only while the tab is visible. A 1920×1200 PNG is too
// large for this lane. A failed read keeps the last frame. The red chip
// waits for two misses in a row, same as the workspace watch
// (watchMisses < 2): one misread must not flash over a frame that is still
// good. A successful read clears that count and the chip. The watch state
// (asleep, 唤醒) stays with the workspace above this component.
//
// 取得控制权 injects touches over adb: taps and drags map from the shown
// image onto the device pixels the frame answer reported. There is no
// keyboard-claim gate on this lane — the bot's own adb input interleaves
// with the person's, and it never blocks on a takeover file like the Linux
// stage does.
export type AndroidScreenLabels = {
    fetching: string;
    stale: string;
    deviceFallback: string;
    viewOnly: string;
    takeControl: string;
    controlling: string;
    back: string;
    home: string;
};

// Faster than the old 1500ms PNG poll. 250ms is the DES-11 live-view pace:
// a 1920×1200 tablet JPEG can refresh without looking like a slideshow.
export const ANDROID_FRAME_POLL_MS = 250;

// Two failed reads in a row, matching the workspace watch (watchMisses < 2).
// One is inside the 2–3 miss bar; three would hold a dead picture too long.
export const ANDROID_FRAME_MISS_BEFORE_STALE = 2;

// A press that moved less than this many device pixels is a tap; anything
// more becomes a swipe from start to end.
const ANDROID_TAP_SLOP_PX = 12;

type FrameSource = (botId: string) => Promise<{ desktop_state?: string; image_base64?: string; mime?: string; device_name?: string; width?: number; height?: number }>;
type InputSource = (botId: string, input: Record<string, unknown>) => Promise<unknown>;

type Props = {
    botId: string;
    labels: AndroidScreenLabels;
    loadFrame?: FrameSource;
    sendInput?: InputSource;
    reason?: string;
};

type FrameInfo = {
    deviceName: string;
    width: number;
    height: number;
};

type PointerSample = { x: number; y: number; at: number };

export function DesktopBotAndroidScreen({ botId, labels, loadFrame, sendInput, reason }: Props) {
    const readFrame = loadFrame || DesktopBotDesktopFrame;
    const writeInput = sendInput || DesktopBotAndroidInput;
    const [frame, setFrame] = useState('');
    const [info, setInfo] = useState<FrameInfo>({ deviceName: '', width: 0, height: 0 });
    const [stale, setStale] = useState(false);
    const [controlling, setControlling] = useState(false);
    const imgRef = useRef<HTMLImageElement | null>(null);
    const pressRef = useRef<PointerSample | null>(null);
    const genRef = useRef(0);
    const missRef = useRef(0);

    useEffect(() => {
        if (!botId) return;
        let alive = true;
        let pending = false;
        const gen = ++genRef.current;
        missRef.current = 0;
        const noteMiss = () => {
            if (!alive || gen !== genRef.current) return;
            const misses = missRef.current + 1;
            missRef.current = misses;
            if (misses < ANDROID_FRAME_MISS_BEFORE_STALE) return;
            setStale(true);
        };
        const tick = async () => {
            if (pending || document.hidden) return;
            pending = true;
            try {
                const out = await readFrame(botId);
                if (!alive || gen !== genRef.current) return;
                if (String(out?.desktop_state || '') !== 'running' || !out?.image_base64) {
                    // asleep keeps the workspace's sleep card; an empty body
                    // is an unknown state, not a picture to swap in. Either
                    // still counts as a miss so one bad answer cannot flash.
                    noteMiss();
                    return;
                }
                missRef.current = 0;
                setStale(false);
                setFrame(`data:${out.mime || 'image/jpeg'};base64,${out.image_base64}`);
                setInfo({
                    deviceName: String(out.device_name || ''),
                    width: Number(out.width || 0),
                    height: Number(out.height || 0),
                });
            } catch {
                noteMiss();
            } finally {
                pending = false;
            }
        };
        void tick();
        const timer = window.setInterval(() => { void tick(); }, ANDROID_FRAME_POLL_MS);
        const onVisible = () => { if (!document.hidden) void tick(); };
        document.addEventListener('visibilitychange', onVisible);
        return () => {
            alive = false;
            genRef.current += 1;
            window.clearInterval(timer);
            document.removeEventListener('visibilitychange', onVisible);
        };
    }, [botId, readFrame]);

    // Client point → device pixel. The frame is drawn object-fit:contain, so
    // the letterbox offsets count in: a click on black sends nothing.
    const devicePoint = (ev: { clientX: number; clientY: number }): PointerSample | null => {
        const img = imgRef.current;
        const w = info.width;
        const h = info.height;
        if (!img || w <= 0 || h <= 0) return null;
        const rect = img.getBoundingClientRect();
        const scale = Math.min(rect.width / w, rect.height / h);
        const drawnW = w * scale;
        const drawnH = h * scale;
        const x = (ev.clientX - rect.left - (rect.width - drawnW) / 2) / scale;
        const y = (ev.clientY - rect.top - (rect.height - drawnH) / 2) / scale;
        if (x < 0 || y < 0 || x >= w || y >= h) return null;
        return { x: Math.floor(x), y: Math.floor(y), at: Date.now() };
    };

    const send = async (input: Record<string, unknown>) => {
        try {
            await writeInput(botId, input);
        } catch {
            // One lost touch is not a state change; the next one retries.
        }
    };

    const onPointerDown = (ev: React.PointerEvent<HTMLImageElement>) => {
        if (!controlling || !ev.isPrimary) return;
        ev.preventDefault();
        // Capture the pointer: a drag that leaves the image still ends on
        // it, so the swipe commits and the press ref never leaks.
        try {
            ev.currentTarget.setPointerCapture(ev.pointerId);
        } catch {
            /* the gesture still works inside the image */
        }
        pressRef.current = devicePoint(ev);
    };

    const onPointerUp = (ev: React.PointerEvent<HTMLImageElement>) => {
        if (!controlling || !ev.isPrimary) return;
        const press = pressRef.current;
        pressRef.current = null;
        if (!press) return;
        const end = devicePoint(ev);
        if (!end) return;
        const dx = end.x - press.x;
        const dy = end.y - press.y;
        if (Math.abs(dx) < ANDROID_TAP_SLOP_PX && Math.abs(dy) < ANDROID_TAP_SLOP_PX) {
            void send({ action: 'tap', x: end.x, y: end.y });
            return;
        }
        // Long drags as swipes: the slower the gesture, the longer the
        // injection, so fling-like flicks stay flicks.
        const duration = Math.min(2000, Math.max(120, end.at - press.at));
        void send({ action: 'swipe', x1: press.x, y1: press.y, x2: end.x, y2: end.y, duration_ms: duration });
    };

    return (
        <div className="desktop-bot-android" data-testid="desktop-bot-android-screen">
            <div className="desktop-bot-android__stage">
                {frame ? (
                    <img
                        ref={imgRef}
                        className={'desktop-bot-android__frame' + (controlling ? ' is-controlling' : '')}
                        data-testid="desktop-bot-android-frame"
                        src={frame}
                        alt={labels.deviceFallback}
                        onPointerDown={onPointerDown}
                        onPointerUp={onPointerUp}
                        onPointerCancel={() => { pressRef.current = null; }}
                        draggable={false}
                    />
                ) : (
                    <div className="desktop-bot-android__loading" data-testid="desktop-bot-android-loading">
                        <span className="desktop-bot-stage__loading-dot" aria-hidden="true" />
                        {reason || labels.fetching}
                    </div>
                )}
            </div>
            <div className="desktop-bot-android__dock" role="group" aria-label={labels.viewOnly}>
                <button
                    type="button"
                    className="desktop-bot-android__mode-btn"
                    data-testid="desktop-bot-android-watch-only"
                    aria-pressed={!controlling}
                    onClick={() => setControlling(false)}
                >
                    {labels.viewOnly}
                </button>
                <button
                    type="button"
                    className="desktop-bot-android__mode-btn"
                    data-testid="desktop-bot-android-take-control"
                    aria-pressed={controlling}
                    disabled={stale && !frame}
                    title={controlling ? labels.controlling : labels.takeControl}
                    onClick={() => setControlling(true)}
                >
                    {controlling ? labels.controlling : labels.takeControl}
                </button>
                {controlling ? (
                    <span className="desktop-bot-android__keys">
                        <button type="button" className="desktop-bot-android__mode-btn" data-testid="desktop-bot-android-key-back" onClick={() => void send({ action: 'key', code: 4 })}>{labels.back}</button>
                        <button type="button" className="desktop-bot-android__mode-btn" data-testid="desktop-bot-android-key-home" onClick={() => void send({ action: 'key', code: 3 })}>{labels.home}</button>
                    </span>
                ) : null}
            </div>
            <div className="desktop-bot-android__meta">
                {info.deviceName ? <span className="desktop-bot-android__chip">{info.deviceName}</span> : null}
                {info.width > 0 && info.height > 0 ? (
                    <span className="desktop-bot-android__chip">{info.width}×{info.height}</span>
                ) : null}
                {stale ? (
                    <span className="desktop-bot-android__chip is-stale" data-testid="desktop-bot-android-stale" role="status">{labels.stale}</span>
                ) : null}
            </div>
        </div>
    );
}
