import { useEffect, useRef, useState } from 'react';
import { DesktopBotAndroidInput, DesktopBotDesktopFrame, DesktopBotIOSSimulatorFrame, DesktopBotIOSSimulatorInput } from '../../../wailsjs/go/main/App';
import { DesktopBotH264Player } from './DesktopBotH264Player';

// DesktopBotAndroidScreen is the 电脑-tab viewer of a phone or tablet bot.
// A redroid container has no browser page to stream, so the picture comes
// from the device itself: the H.264 stream the desktop published, and the
// medium JPEG polled from Hub's frame route when there is no stream or the
// stream does not paint. The frame route is about one frame per poll, only
// while the tab is visible. A 1920×1200 PNG is too large for this lane. A
// failed read keeps the last frame. The red chip waits for two misses in a
// row, same as the workspace watch (watchMisses < 2): one misread must not
// flash over a frame that is still good. A successful read clears that
// count and the chip. Switching bots drops the previous picture before
// paint. The watch state (asleep, 唤醒) stays with the workspace above this
// component.
//
// 取得控制权 injects touches over adb. A tap is a press that barely moved
// on the glass; the pixels sent are the screencap's own, which is the box
// object-fit actually drew. There is no keyboard-claim gate on this lane —
// the bot's own adb input interleaves with the person's, and it never
// blocks on a takeover file like the Linux stage does.
//
// The picture starts as the panel thumbnail. 放大 and 取得控制权 both open
// the same window-filling layer the Linux stage uses for 放大 / 接管: the
// frame keeps its own aspect (a 1080×2400 phone stays portrait, a tablet
// stays whatever the frame reported) and letterboxes in the dark stage.
// 恢复 and Escape return to the thumbnail. 仅观看 drops touch input and
// ends a press that is still down, so a frame waiting on that finger is
// shown; it leaves an enlarged picture enlarged.
export type AndroidScreenLabels = {
    fetching: string;
    stale: string;
    deviceFallback: string;
    viewOnly: string;
    takeControl: string;
    controlling: string;
    back: string;
    home: string;
    expand: string;
    restore: string;
    // keyboard names the surface that carries the desktop keyboard to the
    // device. keyboardError is shown when an injection did not arrive.
    keyboard: string;
    keyboardError: string;
};

// Faster than the old 1500ms PNG poll. 250ms is the DES-11 live-view pace:
// a 1920×1200 tablet JPEG can refresh without looking like a slideshow.
export const ANDROID_FRAME_POLL_MS = 250;

// ANDROID_STREAM_SILENT_MS is how long the H.264 stream may stay quiet
// before the frame route takes over. The device is captured in about a
// fifth of a second and the encoder writes its first picture right away,
// so a stream that painted nothing in eight seconds is not going to.
export const ANDROID_STREAM_SILENT_MS = 8000;

// Two failed reads in a row, matching the workspace watch (watchMisses < 2).
// One is inside the 2–3 miss bar; three would hold a dead picture too long.
export const ANDROID_FRAME_MISS_BEFORE_STALE = 2;

// The picture is stale when the bytes on screen were last confirmed longer
// ago than this. It is NOT three polls: the device behind the route takes
// its own time (a screencap of a phone costs about half a second) and the
// picture that arrives is already a moment old, so a poll that used its
// whole budget is the normal case, not a failure. The chip therefore means
// "nothing new for five seconds": a hung screencap (client timeout 30s)
// still in flight, or a window that stopped polling while it was hidden.
// The device reports the same thing itself (frame_state), and this budget
// is the fallback for a Hub that does not.
export const ANDROID_FRAME_SLOW_MS = 5000;

// simctl screenshot times out at 12s and commonly takes longer than three
// Android polls. The iOS lane keeps the same 250ms cadence (never faster)
// and only marks the picture stale after a full capture budget.
export const IOS_SIM_FRAME_POLL_MS = ANDROID_FRAME_POLL_MS;
export const IOS_SIM_FRAME_SLOW_MS = 12000;

// Decode the next screencap before pointing the visible <img> at it, so a
// new frame replaces the old one instead of flashing blank. A runtime that
// does not decode (or an image that already has) must not wait. A stuck
// decode must not hold the poll either: give up and show the bytes anyway.
function preloadFrame(url: string): Promise<void> {
    const pre = new Image();
    pre.src = url;
    if (pre.complete || typeof pre.decode !== 'function') return Promise.resolve();
    return new Promise(resolve => {
        let settled = false;
        const finish = () => {
            if (settled) return;
            settled = true;
            window.clearTimeout(timer);
            resolve();
        };
        const timer = window.setTimeout(finish, 500);
        pre.decode().then(finish, finish);
    });
}

// ANDROID_TEXT_FLUSH_MS is how long the viewer waits for the next character
// before it sends what was typed as one text. A fast typist then produces
// one request per burst instead of one request per key.
export const ANDROID_TEXT_FLUSH_MS = 80;

// ANDROID_WHEEL_FLUSH_MS is how long a burst of wheel notches waits before
// it becomes one swipe. Trackpads emit a wheel event per frame; each one
// as its own `adb shell input swipe` fills the device queue and the picture
// lags the finger. 80ms is inside the 60–100ms window: a flick still feels
// immediate, and a second of spinning collapses into about a dozen swipes.
export const ANDROID_WHEEL_FLUSH_MS = 80;

// DOM_DELTA_LINE / DOM_DELTA_PAGE have no pixel size of their own. A line
// is the CSS default (the UA line height wheel events are specified
// against); a page is one viewport of the device picture, so a Page-mode
// notch crosses the screen instead of nudging it.
const WHEEL_LINE_PX = 16;

// How far one pixel of wheel travel moves the finger, in device pixels.
// The finger travels opposite the wheel, so a downward notch (deltaY > 0)
// moves the finger up and the content up, revealing what is below. A
// notch that would not move a pixel is dropped.
const WHEEL_DEVICE_PX_PER_DELTA = 1.5;

// A wheel swipe is a flick, not a drag. Long enough for Android to treat
// it as a scroll (under ~50ms some builds inject a tap), short enough that
// the next coalesced swipe is not still travelling when it starts.
const WHEEL_SWIPE_MS = 80;

// One coalesced swipe never crosses more than this fraction of the picture.
// A stuck wheel or a page-mode burst must not fling the list off the screen.
const WHEEL_SWIPE_MAX_FRACTION = 0.6;

type WheelDeltaMode = { readonly DOM_DELTA_PIXEL: 0; readonly DOM_DELTA_LINE: 1; readonly DOM_DELTA_PAGE: 2 };

// One event cannot add more than this, in CSS pixels after deltaMode
// scaling. A stuck wheel or a non-finite-looking huge value must not push
// the burst accumulator to Infinity and drop every later notch with it.
const WHEEL_DELTA_ABS_CAP = 100_000;

// clampWheelTravel keeps one notch and a whole flush window inside the same
// bound. A trackpad can add capped notches until the sum is Infinity, and
// Infinity makes the flush throw the gesture away.
const clampWheelTravel = (v: number) => Math.max(-WHEEL_DELTA_ABS_CAP, Math.min(WHEEL_DELTA_ABS_CAP, v));

// wheelDeltaPixels turns one wheel event into CSS-pixel travel.
// DOM_DELTA_PIXEL is already CSS pixels, the same space as
// getBoundingClientRect. Do not multiply by devicePixelRatio: the later
// map from that CSS box onto the device bitmap already accounts for a 2x
// display, and a second scale would fling twice as far. DOM_DELTA_LINE is
// lines (Firefox and some mice). DOM_DELTA_PAGE is viewports. An unknown
// mode is treated as pixels so a future mode still moves the picture
// instead of being dropped. NaN and Infinity are not travel.
export function wheelDeltaPixels(
    deltaX: number,
    deltaY: number,
    deltaMode: number,
    viewport: { w: number; h: number } = { w: 0, h: 0 },
): { dx: number; dy: number } {
    if (!Number.isFinite(deltaX) || !Number.isFinite(deltaY)) return { dx: 0, dy: 0 };
    const modes = (typeof WheelEvent === 'undefined' ? { DOM_DELTA_PIXEL: 0, DOM_DELTA_LINE: 1, DOM_DELTA_PAGE: 2 } : WheelEvent) as WheelDeltaMode;
    let scaleX = 1;
    let scaleY = 1;
    if (deltaMode === modes.DOM_DELTA_LINE) {
        scaleX = WHEEL_LINE_PX;
        scaleY = WHEEL_LINE_PX;
    } else if (deltaMode === modes.DOM_DELTA_PAGE) {
        scaleX = viewport.w > 0 && Number.isFinite(viewport.w) ? viewport.w : WHEEL_LINE_PX * 20;
        scaleY = viewport.h > 0 && Number.isFinite(viewport.h) ? viewport.h : WHEEL_LINE_PX * 20;
    }
    return { dx: clampWheelTravel(deltaX * scaleX), dy: clampWheelTravel(deltaY * scaleY) };
}

// wheelSwipeGesture folds accumulated wheel travel into one short swipe.
// The finger starts at the wheel point and moves opposite the wheel:
// deltaY > 0 ends above the start (content moves up, revealing what is
// below) and deltaX > 0 ends left of the start. Travel is capped to a
// fraction of the picture and clamped to the bitmap. A nudge below one
// device pixel is not a gesture.
export function wheelSwipeGesture(
    point: { x: number; y: number },
    accX: number,
    accY: number,
    size: { w: number; h: number },
): { x1: number; y1: number; x2: number; y2: number; duration_ms: number } | null {
    if (!Number.isFinite(accX) || !Number.isFinite(accY)) return null;
    if (size.w <= 0 || size.h <= 0) return null;
    const maxX = Math.max(1, Math.floor(size.w * WHEEL_SWIPE_MAX_FRACTION));
    const maxY = Math.max(1, Math.floor(size.h * WHEEL_SWIPE_MAX_FRACTION));
    const clampTravel = (v: number, max: number) => Math.max(-max, Math.min(max, v));
    const travelX = clampTravel(Math.round(-accX * WHEEL_DEVICE_PX_PER_DELTA), maxX);
    const travelY = clampTravel(Math.round(-accY * WHEEL_DEVICE_PX_PER_DELTA), maxY);
    if (travelX === 0 && travelY === 0) return null;
    const clamp = (v: number, max: number) => Math.max(0, Math.min(max - 1, v));
    const x1 = clamp(Math.round(point.x), size.w);
    const y1 = clamp(Math.round(point.y), size.h);
    return {
        x1,
        y1,
        x2: clamp(x1 + travelX, size.w),
        y2: clamp(y1 + travelY, size.h),
        duration_ms: WHEEL_SWIPE_MS,
    };
}

// ANDROID_TEXT_CHUNK_RUNES is the longest text one request carries. The
// device's own `input text` line is bounded, so a long paste is split into
// pieces that each fit.
export const ANDROID_TEXT_CHUNK_RUNES = 100;

// ANDROID_KEY_CODES are the Android keyevent codes for the keys a desktop
// keyboard has and a phone does not. They are the public framework codes
// (KEYCODE_*), all below the 500 the device route accepts. The keys are
// the DOM `KeyboardEvent.key` values, so the map and the browser agree
// on the spelling.
export const ANDROID_KEY_CODES: Record<string, number> = {
    Enter: 66,
    Backspace: 67,
    Tab: 61,
    Delete: 112,
    ArrowUp: 19,
    ArrowDown: 20,
    ArrowLeft: 21,
    ArrowRight: 22,
    Home: 122,
    End: 123,
    PageUp: 92,
    PageDown: 93,
};

// chunkAndroidText splits text into the pieces one request may carry. A
// piece never breaks a character in half: the split is by rune.
export function chunkAndroidText(text: string, limit = ANDROID_TEXT_CHUNK_RUNES): string[] {
    if (!text) return [];
    const runes = Array.from(text);
    if (runes.length <= limit) return [text];
    const chunks: string[] = [];
    for (let i = 0; i < runes.length; i += limit) {
        chunks.push(runes.slice(i, i + limit).join(''));
    }
    return chunks;
}

// A press that moved less than this on the glass is a tap. The threshold is
// CSS pixels, not device pixels: a 2400-tall phone letterboxed into the
// panel makes 12 device pixels only a few screen pixels, so an ordinary
// click was injected as a swipe.
const ANDROID_TAP_SLOP_CSS = 10;

// The bitmap object-fit drew is the screencap. Its pixel size is the adb
// coordinate space. The frame answer's width and height are the profile
// remembered for that orientation, which can lag a rotation; use them only
// when the image has not decoded (natural size is then 0).
function shownFrameSize(img: { naturalWidth: number; naturalHeight: number }, reported: { width: number; height: number }): { w: number; h: number } {
    const w = img.naturalWidth;
    const h = img.naturalHeight;
    if (w > 0 && h > 0) return { w, h };
    return { w: reported.width, h: reported.height };
}

type FrameSource = (botId: string, frameToken?: string) => Promise<{
    desktop_state?: string;
    image_base64?: string;
    mime?: string;
    device_name?: string;
    width?: number;
    height?: number;
    // frame_state is the device's word about the picture: live, stale, or
    // unavailable. frame_token identifies the picture the viewer holds.
    frame_state?: string;
    frame_token?: string;
    age_ms?: number;
    // unchanged means the device answered without the picture because the
    // screen did not change since the last one.
    unchanged?: boolean;
}>;
type InputSource = (botId: string, input: Record<string, unknown>) => Promise<unknown>;

type Props = {
    botId: string;
    labels: AndroidScreenLabels;
    loadFrame?: FrameSource;
    sendInput?: InputSource;
    reason?: string;
    // inputEnabled is false for a screenshot-only iOS Simulator. The picture
    // still polls, but takeover and the Android back/home keys stay hidden.
    inputEnabled?: boolean;
    pollMs?: number;
    staleMs?: number;
    // streamURL is the device's H.264 stream. When it is up the picture is
    // the video and the frame route is not polled: the device would be
    // captured twice, and the two would fight for the same adb device.
    streamURL?: string;
};

type FrameInfo = {
    deviceName: string;
    width: number;
    height: number;
};

type DevicePoint = { x: number; y: number; at: number };
type FrameSize = { w: number; h: number };
type PointerSample = DevicePoint & FrameSize & { pointerId: number; clientX: number; clientY: number };
// A screencap that arrived while a finger was down. Painting it immediately
// changes the letterbox under that finger, so the lift is mapped with the
// press's pixel size onto a different bitmap.
type HeldFrame = { url: string; b64: string; size: string; info: FrameInfo; token: string };

function AndroidExpandIcon() {
    return (
        <svg viewBox="0 0 24 24" width="16" height="16" aria-hidden="true">
            <path fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" d="M9 4H4v5M15 4h5v5M20 15v5h-5M4 15v5h5" />
        </svg>
    );
}

function AndroidRestoreIcon() {
    return (
        <svg viewBox="0 0 24 24" width="16" height="16" aria-hidden="true">
            <path fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" d="M9 4v5H4M15 4v5h5M20 15h-5v5M4 15h5v5" />
        </svg>
    );
}

export function DesktopBotAndroidScreen({ botId, labels, loadFrame, sendInput, reason, inputEnabled = true, pollMs = ANDROID_FRAME_POLL_MS, staleMs = ANDROID_FRAME_SLOW_MS, streamURL = '' }: Props) {
    const readFrame = loadFrame || DesktopBotDesktopFrame;
    const writeInput = sendInput || DesktopBotAndroidInput;
    const canControl = inputEnabled && !!writeInput;
    const [frame, setFrame] = useState('');
    const [info, setInfo] = useState<FrameInfo>({ deviceName: '', width: 0, height: 0 });
    const [stale, setStale] = useState(false);
    // Whether a picture the device painted is on screen. The stale ring and
    // the takeover button follow the picture, not the channel: a hello only
    // says the socket is up, and a socket can be up with nothing on it.
    const paintedRef = useRef(false);
    // The stale flag the picture callbacks read: they run outside a render,
    // so they need the current value without re-creating the callbacks.
    const staleRef = useRef(false);
    staleRef.current = stale;
    const [controlling, setControlling] = useState(false);
    if (!canControl && controlling) setControlling(false);
    // The wheel listener reads this during the event, not at bind time. A
    // click that drops control and a wheel in the same turn must both see
    // the new value: not controlling means do not cancel the wheel and do
    // not send an injection.
    const controllingRef = useRef(false);
    controllingRef.current = canControl && controlling;
    const [expanded, setExpanded] = useState(false);
    const imgRef = useRef<HTMLImageElement | null>(null);
    // The H.264 stream of this device. A stream that keeps failing is not
    // the picture: the polled frame route is the fallback, so the viewer
    // still sees the device.
    const [streamBroken, setStreamBroken] = useState(false);
    // The socket dropped. That is not the same as the stream giving up:
    // the box can still be on screen while JPEG is fetched. The wheel
    // listener must not stay on a picture that is no longer playing.
    const [streamDown, setStreamDown] = useState(false);
    const activeStream = streamURL && !streamBroken ? streamURL : '';
    // A new address is a new socket. The down flag belongs to the address
    // that dropped, not to the one that just replaced it.
    const streamURLRef = useRef(streamURL);
    if (streamURLRef.current !== streamURL) {
        streamURLRef.current = streamURL;
        if (streamDown) setStreamDown(false);
    }
    // The poll effect must not restart for the stream, so the flag lives
    // in a ref.
    const streamOnRef = useRef('');
    streamOnRef.current = activeStream;
    // Which picture the wheel listener is bound to. JPEG and H.264 are
    // different surfaces. A burst accepted on one must not flush onto the
    // other after the switch: the timer would still be live, and the point
    // was mapped against a box that is no longer showing.
    const wheelSurfaceRef = useRef('');
    // The listener currently on the picture. A bot switch has to take it
    // off during render, before the effect cleanup runs, so the ref is
    // created up here with the other picture state.
    const detachWheelRef = useRef<() => void>(() => undefined);
    const streamRef = useRef<HTMLDivElement | null>(null);
    const rootRef = useRef<HTMLDivElement | null>(null);
    const expandRef = useRef<HTMLButtonElement | null>(null);
    const restoreRef = useRef<HTMLButtonElement | null>(null);
    const pressRef = useRef<PointerSample | null>(null);
    const pendingFocus = useRef<'expand' | 'restore' | 'keyboard' | null>(null);
    // The keyboard surface: one focused input over the frame. It carries
    // what the desktop keyboard types to the device.
    const keyboardRef = useRef<HTMLInputElement | null>(null);
    // The text typed since the last flush, and the timer that sends it.
    const textBufferRef = useRef('');
    // Whether the desktop IME just finished a composition. A composed word
    // is one unit: it goes out at once instead of waiting for the pause
    // that ends a typing burst.
    const composedRef = useRef(false);
    const textTimerRef = useRef(0);
    // Wheel notches since the last flush, in pixels after deltaMode
    // conversion, and the device point the coalesced swipe starts at.
    // The timer is the 60–100ms gate: a burst becomes one swipe.
    const wheelAccRef = useRef({ x: 0, y: 0, point: null as DevicePoint | null });
    const wheelTimerRef = useRef(0);
    // The control session that accepted the burst. A flush timer already
    // scheduled, or a swipe already in the injection queue, belongs to this
    // generation. Release and a dead stream bump it so the callback cannot
    // inject after the picture is no longer ours.
    const wheelEpochRef = useRef(0);
    // One injection at a time, in the order it was made. The queue holds
    // what still has to go out; the runner takes the next one when the
    // previous one has landed.
    const queueRef = useRef<Array<() => Promise<void>>>([]);
    const runningRef = useRef(false);
    // Swipe closures still waiting to leave. dropPendingWheel removes these
    // without touching a tap or a keystroke that was queued beside them.
    const wheelSendsRef = useRef<Set<() => Promise<void>>>(new Set());
    // inputEnabled flipping off only clears controlling above. That unbinds
    // the listener. A swipe already in this queue, and the burst still in
    // the accumulator, would still write. controlling is still true on this
    // render; controllingRef was just cleared, so it cannot be the signal.
    // A screenshot-only mount never held control, so it does not bump.
    // setWheelPoint lives further down: this must not set state.
    if (!canControl && controlling) {
        wheelEpochRef.current += 1;
        window.clearTimeout(wheelTimerRef.current);
        wheelTimerRef.current = 0;
        wheelAccRef.current = { x: 0, y: 0, point: null };
        queueRef.current = queueRef.current.filter(run => !wheelSendsRef.current.has(run));
        wheelSendsRef.current.clear();
    }
    const [keyboardError, setKeyboardError] = useState('');
    const shownRef = useRef('');
    const shownSizeRef = useRef('');
    // When those bytes were last confirmed. Polling does not run while the
    // document is hidden, so the in-flight timer never starts for that gap;
    // this clock is what ages the picture across it.
    const shownAtRef = useRef(0);
    // The token of the picture in hand. It goes back with the next poll so
    // a screen that did not change is not sent again.
    const tokenRef = useRef('');
    // Whether the device reports the state of its own picture (frame_state).
    // Once it does, the device is the authority: a poll that takes seconds
    // is the phone refreshing, not a broken screen, so the local clock must
    // not call a working picture stale.
    const deviceSaysRef = useRef(false);
    const heldRef = useRef<HeldFrame | null>(null);
    const genRef = useRef(0);
    const missRef = useRef(0);
    // Which bot the picture, the enlarge layer, and the touch mode belong to.
    // Compared during render so a switch drops the previous phone before paint.
    // The poll generation bumps here too: an in-flight screencap resumes as a
    // microtask, and the effect cleanup that used to be the only fence runs
    // after that microtask. Without this bump the previous phone paints once
    // on the bot just selected.
    const [pictureBot, setPictureBot] = useState(botId);
    if (botId !== pictureBot) {
        // The effect that unbinds the wheel runs after paint. A wheel on the
        // picture still showing this turn would cancel the panel scroll and
        // start a burst for a phone this screen no longer owns. Take the
        // listener off now; the effect's own cleanup removes the same one.
        detachWheelRef.current();
        wheelSurfaceRef.current = '';
        setPictureBot(botId);
        genRef.current += 1;
        shownRef.current = '';
        shownSizeRef.current = '';
        shownAtRef.current = 0;
        tokenRef.current = '';
        deviceSaysRef.current = false;
        missRef.current = 0;
        heldRef.current = null;
        pressRef.current = null;
        pendingFocus.current = null;
        // A queued injection belongs to the phone that was selected. The
        // new one starts with a clean keyboard.
        queueRef.current = [];
        wheelSendsRef.current.clear();
        textBufferRef.current = '';
        window.clearTimeout(textTimerRef.current);
        textTimerRef.current = 0;
        window.clearTimeout(wheelTimerRef.current);
        wheelTimerRef.current = 0;
        wheelAccRef.current = { x: 0, y: 0, point: null };
        wheelEpochRef.current += 1;
        setKeyboardError('');
        setExpanded(false);
        setControlling(false);
        setFrame('');
        setInfo({ deviceName: '', width: 0, height: 0 });
        setStale(false);
    }

    // Paint a screencap that waited out a touch. Polls keep holding while
    // pressRef is set, so every way that press can end has to paint here.
    // A lift the image never hears does not get another chance on the next
    // poll.
    const paintHeld = () => {
        const held = heldRef.current;
        if (!held) return;
        heldRef.current = null;
        shownRef.current = held.b64;
        shownSizeRef.current = held.size;
        shownAtRef.current = Date.now();
        tokenRef.current = held.token;
        setStale(false);
        setFrame(held.url);
        setInfo(held.info);
    };

    // Clear the press and show what it was holding. Returns the sample so a
    // lift can still inject the tap or swipe it measured.
    const finishPress = (pointerId: number): PointerSample | null => {
        const press = pressRef.current;
        if (!press || press.pointerId !== pointerId) return null;
        pressRef.current = null;
        paintHeld();
        return press;
    };

    // 仅观看 abandons the gesture: the phone never saw it (injection is on
    // lift), and the picture has to move again. Capture is released after
    // the press is cleared so the lost-capture event cannot inject it.
    const releaseHeldPress = () => {
        const press = pressRef.current;
        if (!press) return;
        pressRef.current = null;
        paintHeld();
        const img = imgRef.current;
        if (!img || typeof img.hasPointerCapture !== 'function') return;
        try {
            if (img.hasPointerCapture(press.pointerId)) img.releasePointerCapture(press.pointerId);
        } catch {
            /* capture already gone */
        }
    };
    // The poll effect stays up across renders. It has to call the latest
    // release: a hidden document never delivers the lift, and a stale copy
    // would leave the press down.
    const releaseHeldPressRef = useRef(releaseHeldPress);
    releaseHeldPressRef.current = releaseHeldPress;

    const enlarge = () => {
        pendingFocus.current = 'restore';
        setExpanded(true);
    };

    const restore = () => {
        pendingFocus.current = 'expand';
        setExpanded(false);
    };

    useEffect(() => {
        if (!botId) return;
        let alive = true;
        let pending = false;
        let slow = 0;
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
            // The video stream carries the picture. Polling the device
            // again would capture it a second time and fight the stream
            // for the same adb device.
            if (streamOnRef.current) return;
            if (pending || document.hidden) return;
            pending = true;
            // Arm only while a bitmap is up. The timer lives on this effect
            // so a bot switch or unmount cannot mark the next picture stale.
            window.clearTimeout(slow);
            slow = 0;
            // Arm only while a bitmap is up, and only while the device does
            // not report the state of its own picture. A device that says
            // "live" is the authority about its picture: the poll below may
            // take seconds because the phone is refreshing, and the local
            // clock would call that working screen stale.
            if (shownRef.current && !deviceSaysRef.current) {
                // Hidden ticks return above, so this runs on the first look
                // after polling stopped. A picture already older than a
                // healthy capture is stale before the next PNG arrives.
                if (Date.now() - shownAtRef.current >= staleMs) {
                    setStale(true);
                }
                slow = window.setTimeout(() => {
                    if (alive && gen === genRef.current) setStale(true);
                }, staleMs);
            }
            try {
                const out = await readFrame(botId, tokenRef.current);
                if (!alive || gen !== genRef.current) return;
                // The device's own word about the picture. It is asked once
                // and remembered: the local clock is only the fallback for a
                // Hub that does not say.
                if (String(out?.frame_state || '') !== '') deviceSaysRef.current = true;
                if (String(out?.desktop_state || '') !== 'running') {
                    // asleep keeps the workspace's sleep card; an empty body
                    // is an unknown state, not a picture to swap in. Either
                    // still counts as a miss so one bad answer cannot flash.
                    noteMiss();
                    return;
                }
                // The device's word about the picture. A stale answer may
                // still carry the picture: those bytes are the last thing
                // the device showed, and dropping them leaves the panel
                // empty until the next capture lands.
                const staleAnswer = String(out?.frame_state || '') === 'stale';
                if (!out?.image_base64) {
                    if (out?.unchanged) {
                        // The screen did not move. The picture in hand is
                        // the current one, so the clock moves and nothing
                        // is missing.
                        missRef.current = 0;
                        shownAtRef.current = Date.now();
                        if (staleAnswer) setStale(true);
                        else setStale(prev => (prev ? false : prev));
                        return;
                    }
                    if (staleAnswer) {
                        // The device says the screen stopped refreshing and
                        // sent no picture. The last picture stays; the chip
                        // says it is not live.
                        setStale(true);
                        return;
                    }
                    noteMiss();
                    return;
                }
                const b64 = String(out.image_base64);
                const token = String(out.frame_token || '');
                const size = `${Number(out.width || 0)}x${Number(out.height || 0)}|${String(out.device_name || '')}`;
                const held = heldRef.current;
                const sameAsHeld = held != null && held.b64 === b64 && held.size === size;
                const sameAsShown = shownRef.current === b64 && shownSizeRef.current === size;
                // Same bytes as the latest confirmed frame: do not decode
                // again. A phone that has not moved stays fresh. Matching
                // the hold only counts while the finger is still down. Once
                // that press is gone, those bytes are the frame to show.
                // Matching the bitmap already on screen drops a held copy
                // so the lift cannot paint that older screencap back.
                const fingerDown = pressRef.current != null;
                if ((sameAsHeld && fingerDown) || sameAsShown) {
                    if (sameAsShown) heldRef.current = null;
                    shownAtRef.current = Date.now();
                    missRef.current = 0;
                    if (staleAnswer) setStale(true);
                    else setStale(prev => prev ? false : prev);
                    return;
                }
                const url = `data:${out.mime || 'image/jpeg'};base64,${b64}`;
                await preloadFrame(url);
                if (!alive || gen !== genRef.current) return;
                missRef.current = 0;
                const nextInfo = {
                    deviceName: String(out.device_name || ''),
                    width: Number(out.width || 0),
                    height: Number(out.height || 0),
                };
                if (pressRef.current) {
                    heldRef.current = { url, b64, size, info: nextInfo, token };
                    // The token of the held picture goes back with the next
                    // poll even while the finger is down: these are the bytes
                    // the device last gave, so a screen that did not change
                    // is answered without them. Keeping the token of the
                    // older picture on screen would ask the device for a
                    // picture it already sent, and every tick of a drag
                    // would pull a whole JPEG again.
                    tokenRef.current = token;
                    // The bitmap stays put until the finger lifts, but these
                    // bytes were confirmed. The stale clock is the last frame
                    // we actually got, same as a still screen that is not
                    // redrawn, so a drag that keeps receiving frames is not
                    // a failed refresh.
                    shownAtRef.current = Date.now();
                    setStale(staleAnswer);
                    return;
                }
                heldRef.current = null;
                shownRef.current = b64;
                shownSizeRef.current = size;
                shownAtRef.current = Date.now();
                tokenRef.current = token;
                setStale(staleAnswer);
                setFrame(url);
                setInfo(prev => (
                    prev &&
                    prev.deviceName === nextInfo.deviceName &&
                    prev.width === nextInfo.width &&
                    prev.height === nextInfo.height
                        ? prev
                        : nextInfo
                ));
            } catch {
                noteMiss();
            } finally {
                window.clearTimeout(slow);
                slow = 0;
                pending = false;
            }
        };
        void tick();
        const timer = window.setInterval(() => { void tick(); }, pollMs);
        const onVisible = () => {
            if (document.hidden) {
                // Polling is stopped, and the browser does not deliver the
                // lift to a hidden document. End the press or every later
                // screencap stays in the hold.
                releaseHeldPressRef.current();
                return;
            }
            void tick();
        };
        document.addEventListener('visibilitychange', onVisible);
        return () => {
            alive = false;
            genRef.current += 1;
            window.clearTimeout(slow);
            slow = 0;
            window.clearInterval(timer);
            document.removeEventListener('visibilitychange', onVisible);
        };
    }, [botId, readFrame, pollMs, staleMs]);

    // Same cover as the Linux stage: the picture fills the window, so the
    // chat and the rest of the panel leave the tab order until it returns.
    useEffect(() => {
        const root = rootRef.current;
        if (!expanded || !root) return;
        const touched: HTMLElement[] = [];
        let node: HTMLElement | null = root;
        while (node && node !== document.body) {
            const parent: HTMLElement | null = node.parentElement;
            if (!parent) break;
            for (const sibling of parent.children) {
                if (sibling === node || !(sibling instanceof HTMLElement) || sibling.inert) continue;
                sibling.inert = true;
                touched.push(sibling);
            }
            node = parent;
        }
        return () => {
            for (const element of touched) element.inert = false;
        };
    }, [expanded]);

    useEffect(() => {
        if (!expanded) return;
        const onKey = (event: KeyboardEvent) => {
            if (event.key !== 'Escape' || event.defaultPrevented) return;
            const target = event.target;
            // A dialog or a text field above this layer owns Escape.
            if (target instanceof HTMLElement && target.closest('input, textarea, [contenteditable="true"], dialog, [role="dialog"]')) return;
            event.preventDefault();
            pendingFocus.current = 'expand';
            setExpanded(false);
        };
        window.addEventListener('keydown', onKey);
        return () => window.removeEventListener('keydown', onKey);
    }, [expanded]);

    useEffect(() => {
        const which = pendingFocus.current;
        if (!which) return;
        pendingFocus.current = null;
        if (which === 'keyboard') {
            keyboardRef.current?.focus({ preventScroll: true });
            return;
        }
        const node = which === 'restore' ? restoreRef.current : expandRef.current;
        node?.focus({ preventScroll: true });
    }, [expanded]);

    // Taking control hands the keyboard to the device: the picture is the
    // surface now, and the keys a person types must land on the phone.
    useEffect(() => {
        if (!controlling || !canControl) return;
        keyboardRef.current?.focus({ preventScroll: true });
    }, [controlling, canControl]);

    // A wheel over a picture we control must not scroll the panel behind it.
    // React's onWheel is passive at the root, so preventDefault there is a
    // no-op. The listener is the native one, non-passive, on whichever
    // surface is actually showing: the JPEG <img>, or the stream box around
    // the player. It stays up only while control is held. The handler still
    // reads controllingRef: a wheel that arrives after control is dropped
    // (or before it is taken) is left alone and sends nothing. The player
    // keeps its own wheel for a desktop stream; this one must not ride the
    // player's view_only channel. The mapped device point is recorded below,
    // after the letterbox math, and is not injected from here.
    const [wheelPoint, setWheelPoint] = useState<DevicePoint | null>(null);
    // A wheel already counted, but not yet flushed, belongs to the control
    // session that accepted it. Giving the picture back must not let that
    // timer inject a swipe after the surface is view-only again. A swipe
    // already sitting in the injection queue is the same gesture: it has
    // not reached the phone, and the phone is no longer ours to move.
    const dropPendingWheel = () => {
        wheelEpochRef.current += 1;
        window.clearTimeout(wheelTimerRef.current);
        wheelTimerRef.current = 0;
        wheelAccRef.current = { x: 0, y: 0, point: null };
        setWheelPoint(null);
        queueRef.current = queueRef.current.filter(run => !wheelSendsRef.current.has(run));
        wheelSendsRef.current.clear();
    };
    const dropPendingWheelRef = useRef(dropPendingWheel);
    dropPendingWheelRef.current = dropPendingWheel;
    const onPictureWheelRef = useRef<(event: WheelEvent, surface: HTMLElement | null) => void>(() => undefined);
    useEffect(() => {
        if (!controlling || !canControl) return;
        // A dead stream is not a picture. The socket already dropped the
        // burst; the listener must leave with it, or a wheel on the black
        // box still cancels the panel scroll and starts a new one. JPEG
        // takes over only after the next frame arrives, so there is nothing
        // to bind until then. streamDown is the socket; streamBroken is
        // the player giving the picture up for good.
        const showingStream = Boolean(streamURL) && !streamBroken && !streamDown;
        if (!showingStream && !frame) return;
        const surface: HTMLElement | null = showingStream ? streamRef.current : imgRef.current;
        if (!surface) return;
        // The listener moves with the picture. A notch counted on the stream
        // box is not a notch on the JPEG that replaced it, and the reverse
        // is the same. Drop the burst before the new listener is bound, so
        // the old timer cannot inject after the switch. The first bind has
        // nothing to drop.
        const surfaceKey = showingStream ? 'stream' : 'jpeg';
        if (wheelSurfaceRef.current && wheelSurfaceRef.current !== surfaceKey) {
            dropPendingWheelRef.current();
        }
        wheelSurfaceRef.current = surfaceKey;
        const onWheel = (event: WheelEvent) => onPictureWheelRef.current(event, surface);
        surface.addEventListener('wheel', onWheel, { passive: false });
        const detach = () => surface.removeEventListener('wheel', onWheel);
        detachWheelRef.current = detach;
        return () => {
            detach();
            if (detachWheelRef.current === detach) detachWheelRef.current = () => undefined;
        };
    }, [controlling, canControl, activeStream, streamBroken, streamDown, frame]);

    // A pending flush and a queued injection belong to this picture. When
    // the picture goes away they go with it.
    useEffect(() => () => {
        window.clearTimeout(textTimerRef.current);
        textTimerRef.current = 0;
        // The timer and the queue are not the whole gesture. A swipe already
        // taken by the pump is in flight, and it checks the epoch before it
        // writes. Bump that here so unmount cannot inject into a picture
        // this component no longer owns. dropPendingWheel also sets state;
        // this cleanup must not.
        wheelEpochRef.current += 1;
        window.clearTimeout(wheelTimerRef.current);
        wheelTimerRef.current = 0;
        wheelAccRef.current = { x: 0, y: 0, point: null };
        queueRef.current = queueRef.current.filter(run => !wheelSendsRef.current.has(run));
        wheelSendsRef.current.clear();
        queueRef.current = [];
    }, []);

    // Client point → device pixel. The frame is drawn object-fit:contain, so
    // the letterbox offsets count in. A press on the black bars starts
    // nothing. A drag that runs off the bitmap clamps to the edge: the
    // enlarged phone has wide bars, and dropping that swipe would eat the
    // gesture the person just finished. size is fixed for the whole gesture
    // so a decode finishing between press and release cannot mix two spaces.
    // The coordinate space of the device: the bitmap's own pixels while
    // the picture is polled, the size the stream reports otherwise.
    const surfaceSize = (): FrameSize => {
        const img = imgRef.current;
        if (img) return shownFrameSize(img, info);
        return { w: info.width, h: info.height };
    };

    const devicePoint = (ev: { clientX: number; clientY: number }, clamp: boolean, size: FrameSize, surfaceOverride?: HTMLElement | null): DevicePoint | null => {
        // The wheel lands on whichever surface the listener is bound to.
        // Prefer that box: a JPEG frame and the stream wrapper can differ,
        // and measuring the other one shifts the device point. A native
        // wheel's currentTarget is not reliable here (jsdom leaves it null),
        // so the listener passes the element it was attached to.
        const surface = surfaceOverride || ((imgRef.current || streamRef.current) as HTMLElement | null);
        const { w, h } = size;
        if (!surface || w <= 0 || h <= 0) return null;
        const rect = surface.getBoundingClientRect();
        const scale = Math.min(rect.width / w, rect.height / h);
        if (scale <= 0) return null;
        const drawnW = w * scale;
        const drawnH = h * scale;
        let x = (ev.clientX - rect.left - (rect.width - drawnW) / 2) / scale;
        let y = (ev.clientY - rect.top - (rect.height - drawnH) / 2) / scale;
        if (clamp) {
            x = Math.min(w - 1, Math.max(0, x));
            y = Math.min(h - 1, Math.max(0, y));
        } else if (x < 0 || y < 0 || x >= w || y >= h) {
            return null;
        }
        return { x: Math.floor(x), y: Math.floor(y), at: Date.now() };
    };

    // Middle of the device picture. A wheel whose client point cannot be
    // mapped (no surface, or no device size yet) still needs a coordinate
    // inside the bitmap; the later injection uses this instead of dropping
    // the gesture. No size means there is no center to fall back to.
    const deviceCenter = (size: FrameSize): DevicePoint | null => {
        if (size.w <= 0 || size.h <= 0) return null;
        return { x: Math.floor(size.w / 2), y: Math.floor(size.h / 2), at: Date.now() };
    };

    // Map the wheel with the drag's letterbox math, clamped so a notch on
    // the black bars lands on the bitmap edge. devicePoint returns null
    // when the surface or the scale cannot be computed; that case is the
    // center of the picture, not a dropped event.
    //
    // The notch is not injected here. deltaMode is converted to pixels,
    // then accumulated. The flush that folds the burst into one swipe is
    // installed after send, below: it has to call send, and send is a
    // const in this function.
    onPictureWheelRef.current = (event: WheelEvent, surface: HTMLElement | null) => {
        if (!controllingRef.current) return;
        event.preventDefault();
        const size = surfaceSize();
        const mapped = devicePoint(event, true, size, surface);
        const point = mapped ?? deviceCenter(size);
        if (point) setWheelPoint(point);
        if (!point) return;
        const px = wheelDeltaPixels(event.deltaX, event.deltaY, event.deltaMode, size);
        if (!Number.isFinite(px.dx) || !Number.isFinite(px.dy)) return;
        if (px.dx === 0 && px.dy === 0) return;
        const acc = wheelAccRef.current;
        // Each notch is already capped. The window is not: a trackpad burst
        // can add past Number.MAX_VALUE, and Infinity then sticks until the
        // flush throws the whole gesture away.
        acc.x = clampWheelTravel(acc.x + px.dx);
        acc.y = clampWheelTravel(acc.y + px.dy);
        acc.point = point;
        if (wheelTimerRef.current) return;
        const epoch = wheelEpochRef.current;
        wheelTimerRef.current = window.setTimeout(() => {
            if (epoch !== wheelEpochRef.current) return;
            flushWheelRef.current();
        }, ANDROID_WHEEL_FLUSH_MS);
    };

    // One injection at a time, in the order it was made. A tap that opens
    // a field and the text typed after it must arrive in that order. A lost
    // touch is not a state change; the next one retries. A lost keystroke
    // is reported, because the person is looking at a phone that did not
    // receive the word.
    const send = (input: Record<string, unknown>, reportError = false, wheel = false) => {
        const epoch = wheel ? wheelEpochRef.current : 0;
        // A release or a dead stream can land between flush and enqueue.
        // Do not park that swipe behind a tap that is still in flight.
        if (wheel && epoch !== wheelEpochRef.current) return;
        const run = async () => {
            wheelSendsRef.current.delete(run);
            // Released, switched bot, or the stream died while this swipe
            // waited its turn. The phone is no longer ours to move.
            if (wheel && epoch !== wheelEpochRef.current) return;
            try {
                await writeInput(botId, input);
                if (reportError) setKeyboardError('');
            } catch (err) {
                if (!reportError) return;
                const message = err instanceof Error ? err.message : String(err ?? '');
                setKeyboardError(message || 'input failed');
            }
        };
        if (wheel) wheelSendsRef.current.add(run);
        queueRef.current.push(run);
        if (runningRef.current) return;
        runningRef.current = true;
        // The first injection leaves at once: a tap must not wait for a
        // microtask it does not need.
        const pump = () => {
            const next = queueRef.current.shift();
            if (!next) {
                runningRef.current = false;
                return;
            }
            next().then(pump, pump);
        };
        pump();
    };

    // The text typed since the last flush travels as one request. The flush
    // happens when the typist pauses.
    const flushText = () => {
        window.clearTimeout(textTimerRef.current);
        textTimerRef.current = 0;
        const text = textBufferRef.current;
        textBufferRef.current = '';
        if (!text) return;
        for (const chunk of chunkAndroidText(text)) {
            send({ action: 'text', text: chunk }, true);
        }
    };
    // The timer must reach the latest flush.
    const flushTextRef = useRef(flushText);
    flushTextRef.current = flushText;

    // One timer folds the wheel burst into a single short swipe. Installed
    // here, after send: the callback closes over the injection queue. A
    // lost flick is not a state change; the next notch retries.
    const flushWheelRef = useRef<() => void>(() => undefined);
    flushWheelRef.current = () => {
        wheelTimerRef.current = 0;
        const epoch = wheelEpochRef.current;
        const acc = wheelAccRef.current;
        wheelAccRef.current = { x: 0, y: 0, point: null };
        if (epoch !== wheelEpochRef.current || !controllingRef.current || !acc.point) return;
        const gesture = wheelSwipeGesture(acc.point, acc.x, acc.y, surfaceSize());
        if (!gesture) return;
        send({ action: 'swipe', ...gesture }, false, true);
    };

    const pushText = (value: string) => {
        if (!value) return;
        textBufferRef.current += value;
        window.clearTimeout(textTimerRef.current);
        textTimerRef.current = window.setTimeout(() => flushTextRef.current(), ANDROID_TEXT_FLUSH_MS);
    };

    const focusKeyboard = () => {
        if (!canControl || !controlling) return;
        keyboardRef.current?.focus({ preventScroll: true });
    };

    // The desktop keyboard types into the device, not into the app. Plain
    // characters arrive as a change event; what an IME composed (a Chinese
    // word, say) arrives when the composition ends.
    const onKeyboardChange = (ev: React.ChangeEvent<HTMLInputElement>) => {
        const el = ev.currentTarget;
        const value = el.value;
        // The IME is still composing: the value is the raw pinyin, not the
        // character the typist meant.
        if ((ev.nativeEvent as { isComposing?: boolean }).isComposing) return;
        el.value = '';
        const composed = composedRef.current;
        composedRef.current = false;
        pushText(value);
        // A composed word is complete: it does not wait for the pause
        // that ends a typing burst.
        if (composed) flushTextRef.current();
    };

    const onKeyboardCompositionEnd = () => {
        composedRef.current = true;
        // The composed text is delivered as a change event right after
        // this. A runtime that does not deliver it leaves the text in the
        // input, and the fallback below sends it.
        window.setTimeout(() => {
            const el = keyboardRef.current;
            if (!el || !el.value) return;
            const value = el.value;
            el.value = '';
            pushText(value);
            flushTextRef.current();
        }, 0);
    };

    const onKeyboardKeyDown = (ev: React.KeyboardEvent<HTMLInputElement>) => {
        if (!canControl || !controlling) return;
        // A composition in flight belongs to the desktop IME. Its text
        // arrives as a change event when the composition ends.
        if (ev.nativeEvent.isComposing || ev.key === 'Process') return;
        if (ev.key === 'Escape') {
            // The enlarged layer owns Escape, the same way the window
            // handler does. The phone's back key has its own button.
            if (expanded) {
                ev.preventDefault();
                pendingFocus.current = 'expand';
                setExpanded(false);
            }
            return;
        }
        const code = ANDROID_KEY_CODES[ev.key];
        if (code === undefined) return;
        // Ctrl and Alt combinations belong to the desktop app, not to the
        // phone.
        if (ev.ctrlKey || ev.metaKey || ev.altKey) return;
        ev.preventDefault();
        // The characters typed so far go first: the device must see them
        // before the key that follows them.
        flushTextRef.current();
        send({ action: 'key', code }, true);
    };

    const onPointerDown = (ev: React.PointerEvent<HTMLElement>) => {
        // button 0 is the primary button and every touch. A right-click is
        // not a tap on the phone.
        if (!controlling || !ev.isPrimary || ev.button !== 0) return;
        // The keyboard follows the picture: a press here takes the
        // keyboard with it, so the next key the person types goes to the
        // device.
        focusKeyboard();
        const size = surfaceSize();
        const point = devicePoint(ev, false, size);
        // A miss on the black bars starts nothing. It must not clear a
        // press that is already down: that would drop the hold without
        // painting it.
        if (!point) return;
        pressRef.current = { ...point, ...size, pointerId: ev.pointerId, clientX: ev.clientX, clientY: ev.clientY };
        ev.preventDefault();
        // Capture only a press that landed on the bitmap. A press on the
        // black bars must not steal the pointer from 恢复.
        try {
            ev.currentTarget.setPointerCapture(ev.pointerId);
        } catch {
            /* the gesture still works inside the image */
        }
    };

    const onPointerUp = (ev: React.PointerEvent<HTMLElement>) => {
        // Controlling is not checked again. The press was admitted while it
        // was on; 仅观看 clears that press itself. A lift that still finds
        // it has to finish, or the picture keeps holding.
        if (ev.button !== 0) return;
        const press = finishPress(ev.pointerId);
        if (!press) return;
        const end = devicePoint(ev, true, press);
        if (end) {
            const dx = ev.clientX - press.clientX;
            const dy = ev.clientY - press.clientY;
            if (Math.hypot(dx, dy) < ANDROID_TAP_SLOP_CSS) {
                void send({ action: 'tap', x: end.x, y: end.y });
            } else {
                // Long drags as swipes: the slower the gesture, the longer the
                // injection, so fling-like flicks stay flicks.
                const duration = Math.min(2000, Math.max(120, end.at - press.at));
                void send({ action: 'swipe', x1: press.x, y1: press.y, x2: end.x, y2: end.y, duration_ms: duration });
            }
        }
    };

    // The device size comes from the stream's hello: the picture is not a
    // bitmap any more, so its natural size is not the adb coordinate
    // space.
    const onStreamDisconnect = () => {
        if (paintedRef.current) setStale(true);
        // The socket is gone. A burst accepted on that picture must not
        // inject after it. The listener is taken off here, not on the next
        // render: a wheel can arrive in the same turn, before the effect
        // that watches streamDown runs.
        setStreamDown(true);
        detachWheelRef.current();
        dropPendingWheelRef.current();
    };
    const onStreamHello = (info: { deviceWidth?: number; deviceHeight?: number; deviceName?: string }) => {
        const w = info.deviceWidth || 0;
        const h = info.deviceHeight || 0;
        const name = info.deviceName || '';
        if (!w || !h) return;
        setInfo(current => (
            current.width === w && current.height === h && (!name || current.deviceName === name)
                ? current
                : { width: w, height: h, deviceName: name || current.deviceName }
        ));
    };

    // A picture the device painted reached the screen: the picture is
    // live, whatever the polled frame route said before the stream took
    // over. A stale flag left over from the frame route kept the takeover
    // button disabled over a picture that was moving.
    const onStreamFrame = () => {
        paintedRef.current = true;
        if (staleRef.current) setStale(false);
    };

    // The stream box keeps the device's aspect, so the picture is not
    // stretched and a touch lands where it looks like it lands. The
    // expanded layer drops it: there the box fills the stage and the canvas
    // letterboxes the picture itself (object-fit: contain), and an aspect
    // ratio would make the box taller than the stage.
    const streamStyle = !expanded && info.width > 0 && info.height > 0
        ? { aspectRatio: `${info.width} / ${info.height}` }
        : undefined;

    const fitButton = expanded ? (
        <button
            type="button"
            ref={restoreRef}
            className="desktop-bot-android__fit is-restore"
            data-testid="desktop-bot-android-restore"
            aria-keyshortcuts="Escape"
            onClick={restore}
        >
            <AndroidRestoreIcon />
            {labels.restore}
        </button>
    ) : (
        <button
            type="button"
            ref={expandRef}
            className="desktop-bot-android__fit"
            data-testid="desktop-bot-android-expand"
            aria-label={labels.expand}
            title={labels.expand}
            onClick={enlarge}
        >
            <AndroidExpandIcon />
        </button>
    );

    // The mapped wheel point is visible to the next step and to tests.
    // It exists only while control is held: a watching picture must not
    // keep a coordinate from a gesture that is no longer allowed.
    const shownWheel = controlling && canControl ? wheelPoint : null;

    return (
        <div
            ref={rootRef}
            className={'desktop-bot-android' + (expanded ? ' is-expanded' : '')}
            data-testid="desktop-bot-android-screen"
            data-wheel-x={shownWheel ? String(shownWheel.x) : undefined}
            data-wheel-y={shownWheel ? String(shownWheel.y) : undefined}
        >
            <div className="desktop-bot-android__stage">
                {activeStream || frame ? (
                    <div className={'desktop-bot-android__picture' + (stale ? ' is-stale' : '')}>
                        {activeStream ? (
                            <div
                                ref={streamRef}
                                className="desktop-bot-android__stream"
                                style={streamStyle}
                                data-testid="desktop-bot-android-stream"
                                onPointerDown={onPointerDown}
                                onPointerUp={onPointerUp}
                                onPointerCancel={ev => {
                                    finishPress(ev.pointerId);
                                }}
                                onPointerLeave={ev => {
                                    // A drag that captured the pointer keeps going
                                    // off the picture and clamps at the edge.
                                    const press = pressRef.current;
                                    if (!press || press.pointerId !== ev.pointerId) return;
                                    const target = ev.currentTarget;
                                    if (typeof target.hasPointerCapture === 'function' && target.hasPointerCapture(ev.pointerId)) return;
                                    finishPress(ev.pointerId);
                                }}
                                onLostPointerCapture={ev => {
                                    finishPress(ev.pointerId);
                                }}
                                onContextMenu={ev => {
                                    // Watch mode is a picture. While controlling,
                                    // the picture is a touch surface: the browser
                                    // menu cancels the gesture that is still down.
                                    if (controlling) ev.preventDefault();
                                }}
                            >
                                <DesktopBotH264Player
                                    url={activeStream}
                                    streamWidth={0}
                                    // This picture injects from the box around
                                    // the player. The player's own wheel would
                                    // cancel the panel scroll on a view-only
                                    // channel and, if that channel ever opened
                                    // input, send a second gesture.
                                    wheelEnabled={false}
                                    onHello={onStreamHello}
                                    onFrame={onStreamFrame}
                                    // The channel died: the picture on screen
                                    // is the last frame of a dead channel. With
                                    // nothing painted yet there is no picture
                                    // to doubt, so the empty state stays clean.
                                    onDisconnect={onStreamDisconnect}
                                    onStreamFailed={() => { setStreamBroken(true); }}
                                    // A phone has no noVNC page to fall back to:
                                    // the frame route is the fallback, and it is
                                    // only worth taking when the stream stays
                                    // silent.
                                    silentFallbackMs={ANDROID_STREAM_SILENT_MS}
                                />
                            </div>
                        ) : (
                            <img
                                ref={imgRef}
                                className={'desktop-bot-android__frame' + (controlling ? ' is-controlling' : '')}
                                data-testid="desktop-bot-android-frame"
                                src={frame}
                                alt={labels.deviceFallback}
                                onPointerDown={onPointerDown}
                                onPointerUp={onPointerUp}
                                onPointerCancel={ev => {
                                    finishPress(ev.pointerId);
                                }}
                                onPointerLeave={ev => {
                                    // A drag that captured the pointer keeps going
                                    // off the bitmap and clamps at the edge. Without
                                    // capture the lift lands on another element and
                                    // this press would hold the picture forever.
                                    const press = pressRef.current;
                                    if (!press || press.pointerId !== ev.pointerId) return;
                                    const target = ev.currentTarget;
                                    if (typeof target.hasPointerCapture === 'function' && target.hasPointerCapture(ev.pointerId)) return;
                                    finishPress(ev.pointerId);
                                }}
                                onLostPointerCapture={ev => {
                                    finishPress(ev.pointerId);
                                }}
                                onContextMenu={ev => {
                                    // Watch mode is a picture. While controlling, the
                                    // bitmap is a touch surface: the browser image
                                    // menu cancels the gesture that is still down.
                                    if (controlling) ev.preventDefault();
                                }}
                                draggable={false}
                            />
                        )}
                        {fitButton}
                        {canControl && controlling ? (
                            <input
                                ref={keyboardRef}
                                className="desktop-bot-android__keyboard"
                                data-testid="desktop-bot-android-keyboard"
                                aria-label={labels.keyboard}
                                autoComplete="off"
                                autoCorrect="off"
                                autoCapitalize="off"
                                spellCheck={false}
                                onChange={onKeyboardChange}
                                onKeyDown={onKeyboardKeyDown}
                                onCompositionEnd={onKeyboardCompositionEnd}
                            />
                        ) : null}
                    </div>
                ) : (
                    <div className={'desktop-bot-android__picture is-empty' + (stale ? ' is-stale' : '')}>
                        <div
                            className="desktop-bot-android__loading"
                            data-testid={stale ? 'desktop-bot-android-stale' : 'desktop-bot-android-loading'}
                            role={stale ? 'status' : undefined}
                        >
                            {stale ? null : <span className="desktop-bot-stage__loading-dot" aria-hidden="true" />}
                            {stale ? labels.stale : (reason || labels.fetching)}
                        </div>
                        {expanded ? fitButton : null}
                    </div>
                )}
            </div>
            <div className="desktop-bot-android__dock" role="group" aria-label={labels.viewOnly}>
                <button
                    type="button"
                    className="desktop-bot-android__mode-btn"
                    data-testid="desktop-bot-android-watch-only"
                    aria-pressed={!controlling}
                    onClick={() => {
                        releaseHeldPress();
                        dropPendingWheel();
                        setControlling(false);
                    }}
                >
                    {labels.viewOnly}
                </button>
                {canControl ? (
                <button
                    type="button"
                    className="desktop-bot-android__mode-btn"
                    data-testid="desktop-bot-android-take-control"
                    aria-pressed={controlling}
                    disabled={stale && !frame}
                    title={controlling ? labels.controlling : labels.takeControl}
                    onClick={() => {
                        setControlling(true);
                        if (!expanded) {
                            enlarge();
                            // The keyboard is the surface now: it takes the
                            // focus the restore button would have taken.
                            pendingFocus.current = 'keyboard';
                        }
                    }}
                >
                    {controlling ? labels.controlling : labels.takeControl}
                </button>
                ) : null}
                {canControl && controlling ? (
                    <span className="desktop-bot-android__keys">
                        <button type="button" className="desktop-bot-android__mode-btn" data-testid="desktop-bot-android-key-back" onClick={() => void send({ action: 'key', code: 4 })}>{labels.back}</button>
                        <button type="button" className="desktop-bot-android__mode-btn" data-testid="desktop-bot-android-key-home" onClick={() => void send({ action: 'key', code: 3 })}>{labels.home}</button>
                    </span>
                ) : null}
            </div>
            <div className="desktop-bot-android__meta">
                {info.deviceName ? <span className="desktop-bot-android__fact">{info.deviceName}</span> : null}
                {info.width > 0 && info.height > 0 ? (
                    <span className="desktop-bot-android__fact">{info.width}×{info.height}</span>
                ) : null}
                {stale && frame ? (
                    <span className="desktop-bot-android__chip is-stale" data-testid="desktop-bot-android-stale" role="status">{labels.stale}</span>
                ) : null}
                {keyboardError ? (
                    <span
                        className="desktop-bot-android__chip is-error"
                        data-testid="desktop-bot-android-keyboard-error"
                        role="status"
                        title={keyboardError}
                    >
                        {labels.keyboardError}
                    </span>
                ) : null}
            </div>
        </div>
    );
}
