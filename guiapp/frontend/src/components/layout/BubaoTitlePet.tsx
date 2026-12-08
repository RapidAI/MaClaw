import { memo, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { GetPetPackPreviewDataURL, GetPetPackStateFrameDataURL } from '../../../wailsjs/go/main/App';
import { getPetSkinOption } from '../petSkins';
import { bubaoTitleFrame, bubaoTitlePreload, bubaoTitleStand, bubaoTitleWalk } from './bubaoTitleFrames';
import {
    BUBAO_STROLL_MIN_SPAN,
    BUBAO_STROLL_STOP_SELECTORS,
    createStrollState,
    stepStroll,
    strollSpan,
    type StrollSample,
    type StrollState,
} from './bubaoTitleStroll';

const SLOT_FALLBACK = 40;
/** Below this, a pause stays on the animation clock instead of a timer. */
const PAUSE_SLEEP_MS = 40;

interface Travel {
    startX: number;
    y: number;
    span: number;
    /** False when the bar has no box. A hidden tab is not a narrow bar. */
    laidOut: boolean;
}

interface Clock {
    purpose: 'pause' | 'frame' | 'measure';
    kind: 'raf' | 'timeout';
    id: number;
}

interface Painted {
    src: string;
    want: string;
    waiting: string;
    transform: string;
    phase: string;
    facing: string;
    moving: boolean;
}

/** Successful pack portraits only. A miss stays out so a later read can succeed. */
const portraitCache = new Map<string, string>();
const portraitInflight = new Map<string, Promise<string>>();

function nowMs(): number {
    return typeof performance !== 'undefined' ? performance.now() : Date.now();
}

function prefersReducedMotion(): boolean {
    return typeof window.matchMedia === 'function'
        && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
}

function usePrefersReducedMotion(): boolean {
    const [reduce, setReduce] = useState(prefersReducedMotion);
    useEffect(() => {
        if (typeof window.matchMedia !== 'function') return undefined;
        const mq = window.matchMedia('(prefers-reduced-motion: reduce)');
        const onChange = () => setReduce(mq.matches);
        onChange();
        if (typeof mq.addEventListener === 'function') {
            mq.addEventListener('change', onChange);
            return () => mq.removeEventListener('change', onChange);
        }
        const legacy = mq as MediaQueryList & {
            addListener?: (listener: () => void) => void;
            removeListener?: (listener: () => void) => void;
        };
        legacy.addListener?.(onChange);
        return () => legacy.removeListener?.(onChange);
    }, []);
    return reduce;
}

/** Baked walk reels exist only for the official ragdoll. Empty and the legacy
 * clawmate id are that same character. Every other pack walks on its portrait. */
function titleReel(skin: string): 'ragdoll' | 'portrait' {
    const id = (skin || '').trim().toLowerCase();
    if (id === '' || id === 'ragdoll' || id === 'clawmate') return 'ragdoll';
    return 'portrait';
}

function skinStrolls(reduce: boolean): boolean {
    return !reduce;
}

function portraitKey(skin: string): string {
    return (skin || '').trim().toLowerCase();
}

async function readPackPortrait(skin: string): Promise<string> {
    try {
        if (typeof GetPetPackStateFrameDataURL === 'function') {
            const frame = await GetPetPackStateFrameDataURL(skin, 'idle', 'default');
            if (typeof frame === 'string' && frame.startsWith('data:image/')) return frame;
        }
        if (typeof GetPetPackPreviewDataURL === 'function') {
            const preview = await GetPetPackPreviewDataURL(skin);
            if (typeof preview === 'string' && preview.startsWith('data:image/')) return preview;
        }
    } catch {
        // The builtin picture still walks when the pack preview cannot be read.
    }
    return '';
}

function loadPetPortrait(skin: string): Promise<string> {
    const key = portraitKey(skin);
    const hit = portraitCache.get(key);
    if (hit) return Promise.resolve(hit);
    const pending = portraitInflight.get(key);
    if (pending) return pending;
    const job = readPackPortrait(skin).then((url) => {
        if (url.startsWith('data:image/')) portraitCache.set(key, url);
        return url;
    });
    portraitInflight.set(key, job);
    void job.finally(() => {
        if (portraitInflight.get(key) === job) portraitInflight.delete(key);
    });
    return job;
}

/** Tests share this module cache. A leaked portrait would skip the next load. */
export function clearBubaoTitlePortraitsForTests(): void {
    portraitCache.clear();
    portraitInflight.clear();
}

function usePetPortrait(skin: string, reel: 'ragdoll' | 'portrait'): string {
    const fallback = getPetSkinOption(skin).image;
    const key = portraitKey(skin);
    const [src, setSrc] = useState(() => (reel === 'portrait' && portraitCache.get(key)) || fallback);
    useEffect(() => {
        if (reel !== 'portrait') return undefined;
        const hit = portraitCache.get(key);
        if (hit) {
            setSrc(hit);
            return undefined;
        }
        // Keep the picture already on screen. Putting the ragdoll fallback up
        // here flashes the wrong character between two pack skins, and again
        // when this load finishes.
        let cancelled = false;
        void loadPetPortrait(skin).then((next) => {
            if (cancelled) return;
            setSrc(next.startsWith('data:image/') ? next : fallback);
        });
        return () => {
            cancelled = true;
        };
    }, [skin, reel, fallback, key]);
    return reel === 'ragdoll' ? bubaoTitleStand : (src || fallback);
}

function requestClock(cb: (t: number) => void, purpose: Clock['purpose']): Clock {
    if (typeof requestAnimationFrame === 'function') {
        return { purpose, kind: 'raf', id: requestAnimationFrame(cb) };
    }
    return {
        purpose,
        kind: 'timeout',
        id: window.setTimeout(() => cb(nowMs()), 80),
    };
}

function cancelClock(clock: Clock | null) {
    if (!clock) return;
    if (clock.kind === 'raf' && typeof cancelAnimationFrame === 'function') cancelAnimationFrame(clock.id);
    else window.clearTimeout(clock.id);
}

function measureTravel(slot: HTMLElement, img: HTMLImageElement, bar: HTMLElement): Travel {
    // display:none (the AI tab's hidden attribute) collapses every offset to 0.
    // That is an absent box, not a bar too narrow to cross. Stepping it would
    // march her home and throw away the pause.
    if (bar.offsetWidth <= 0) return { startX: 0, y: 0, span: 0, laidOut: false };
    const width = slot.offsetWidth || img.offsetWidth || SLOT_FALLBACK;
    const startX = slot.offsetLeft;
    const y = slot.offsetTop;
    const stop = BUBAO_STROLL_STOP_SELECTORS
        .map((sel) => bar.querySelector(sel))
        .find((el): el is HTMLElement => el instanceof HTMLElement);
    const stopLeft = stop ? stop.offsetLeft : startX + width;
    return { startX, y, span: strollSpan(startX, stopLeft, width), laidOut: true };
}

const ragdollFrameSet = new Set<string>(bubaoTitlePreload);

function preloadFrame(src: string, frames: Map<string, HTMLImageElement>) {
    if (frames.has(src)) return;
    const image = new Image();
    image.src = src;
    frames.set(src, image);
    if (typeof image.decode === 'function') image.decode().catch(() => {});
}

/** Pack portraits are large. Keep the one on screen; the ragdoll reel stays. */
function dropOtherPortraits(url: string, frames: Map<string, HTMLImageElement>) {
    if (ragdollFrameSet.has(url)) return;
    for (const key of frames.keys()) {
        if (key !== url && !ragdollFrameSet.has(key)) frames.delete(key);
    }
}

/** Pictures whose bitmap is ready. `complete` only means the bytes arrived. */
const decodedPictures = new WeakSet<HTMLImageElement>();

/**
 * Swap the visible picture only once `url` can be shown. Assigning src on the
 * on-screen img starts a new decode and drops the current bitmap, so a pack
 * portrait that arrives mid-stroll blanks her for a frame. The decode happens
 * on a separate Image; the walker keeps the previous picture until it is ready.
 * A failed decode still publishes, or a later frame never replaces the old one.
 */
function commitPicture(
    img: HTMLImageElement,
    url: string,
    painted: Painted,
    frames: Map<string, HTMLImageElement>,
    stopped: { current: boolean },
) {
    if (!url || stopped.current) return;
    if (url === painted.src || img.getAttribute('src') === url) {
        painted.src = url;
        painted.want = url;
        painted.waiting = '';
        return;
    }
    painted.want = url;
    let ready = frames.get(url);
    if (!ready) {
        dropOtherPortraits(url, frames);
        ready = new Image();
        ready.src = url;
        frames.set(url, ready);
    }
    const picture = ready;
    const publish = () => {
        if (stopped.current || painted.want !== url) return;
        if (img.getAttribute('src') !== url) img.src = url;
        painted.src = url;
        painted.waiting = '';
        decodedPictures.add(picture);
    };
    // `complete` flips when the bytes arrive, which for a data URL is the
    // same turn, before a bitmap exists. Assigning src then blanks the
    // walker. Wait for decode(). A pre-decoded frame swaps immediately.
    // jsdom has no decode, so the tests still swap in the same turn.
    if (typeof picture.decode !== 'function' || decodedPictures.has(picture)) {
        publish();
        return;
    }
    if (painted.waiting === url) return;
    painted.waiting = url;
    picture.decode().then(publish).catch(publish);
}

function paintPet(
    img: HTMLImageElement,
    walker: HTMLElement,
    travel: Travel,
    sample: StrollSample,
    painted: Painted,
    frames: Map<string, HTMLImageElement>,
    reel: 'ragdoll' | 'portrait',
    portrait: string,
    stopped: { current: boolean },
) {
    const next = reel === 'ragdoll' ? bubaoTitleFrame(sample.phase, sample.frame) : (portrait || painted.src);
    if (next && next !== painted.src) commitPicture(img, next, painted, frames, stopped);
    // Travel lives on the walker. The portrait's bob is a CSS animation on the
    // picture, so a stand can sleep the animation clock without freezing the bob.
    // CSS applies the rightmost function first: mirror around the sprite,
    // then translate. Writing the mirror on the left would flip the travel.
    const flip = sample.facing === 'left' ? ' scaleX(-1)' : '';
    const transform = `translate3d(${Math.round(travel.startX + sample.x)}px, ${Math.round(travel.y)}px, 0)${flip}`;
    if (transform !== painted.transform) {
        walker.style.transform = transform;
        painted.transform = transform;
    }
    const moving = sample.phase === 'walk' || sample.phase === 'march';
    if (moving !== painted.moving) {
        walker.classList.toggle('is-moving', moving);
        painted.moving = moving;
    }
    if (sample.phase !== painted.phase) {
        img.dataset.phase = sample.phase;
        painted.phase = sample.phase;
    }
    if (sample.facing !== painted.facing) {
        img.dataset.facing = sample.facing;
        painted.facing = sample.facing;
    }
}

/**
 * Title mascot. She is taken out of the name slot and hung on the bar, then
 * walks to just before the first window button. The official ragdoll uses her
 * baked reels. Any other skin from 设置 → 宠物 walks the same path on its
 * portrait. `animate` carries the app's own motion switch; without it the
 * browser's reduced-motion query decides.
 */
export const BubaoTitlePet = memo(function BubaoTitlePet({ skin, animate }: { skin: string; animate?: boolean }) {
    const slotRef = useRef<HTMLSpanElement>(null);
    const walkerRef = useRef<HTMLSpanElement>(null);
    const imgRef = useRef<HTMLImageElement>(null);
    const reduce = usePrefersReducedMotion();
    const reel = titleReel(skin);
    const portrait = usePetPortrait(skin, reel);
    const portraitRef = useRef(portrait);
    portraitRef.current = portrait;
    // The stroll clock and the portrait swap share one picture. A fresh object
    // per effect would let a late decode paint over the skin that replaced it.
    const paintedRef = useRef<Painted>({ src: '', want: '', waiting: '', transform: '', phase: '', facing: '', moving: false });
    const framesRef = useRef(new Map<string, HTMLImageElement>());
    const stoppedRef = useRef(false);
    // 设置 → 宠物 decides whether the pet moves. The browser's
    // prefers-reduced-motion query is only a fallback for callers that do not
    // pass the app's own switch: in this WebView it reports the *display's*
    // animation capability, so the mascot froze as soon as the window landed
    // on the other monitor.
    const stroll = animate === undefined ? skinStrolls(reduce) : animate;

    useLayoutEffect(() => {
        if (!stroll) return undefined;
        const img = imgRef.current;
        const walker = walkerRef.current;
        const slot = slotRef.current;
        const bar = slot?.closest('.bubao-chat__bar');
        if (!img || !walker || !slot || !(bar instanceof HTMLElement)) return undefined;

        stoppedRef.current = false;
        const frames = framesRef.current;
        const painted = paintedRef.current;
        // An in-flight decode from the previous reel must not land on this one.
        painted.src = '';
        painted.want = '';
        painted.waiting = '';
        painted.transform = '';
        painted.phase = '';
        painted.facing = '';
        painted.moving = false;
        if (reel === 'ragdoll') {
            for (const frame of bubaoTitlePreload) preloadFrame(frame, frames);
        }

        let state: StrollState = createStrollState();
        let travel = measureTravel(slot, img, bar);
        let last = nowMs();
        let clock: Clock | null = null;
        let measureClock: Clock | null = null;
        let parked = false;
        // A portrait has one picture. The baked acts would freeze that picture
        // in place, so only the ragdoll reel rolls them. The default rng never acts.
        const rng = reel === 'portrait' ? undefined : Math.random;

        const pose = (dt: number) => {
            const stepped = stepStroll(state, dt, travel.span, bubaoTitleWalk.length, rng);
            state = stepped.state;
            paintPet(img, walker, travel, stepped.sample, painted, frames, reel, portraitRef.current, stoppedRef);
            // The tick that finishes an endpoint act still reports that act's
            // last frame, while pauseMs is already the stand pause. Sleeping
            // on that sample would freeze the bend, rest, or hop for the
            // whole pause. Paint the stand before the sleep.
            if (state.act === 'none' && state.pauseMs > 0 && stepped.sample.phase !== 'pause') {
                const stood = stepStroll(state, 0, travel.span, bubaoTitleWalk.length);
                state = stood.state;
                paintPet(img, walker, travel, stood.sample, painted, frames, reel, portraitRef.current, stoppedRef);
            }
        };

        const onClock = (now: number) => {
            if (stoppedRef.current || parked) return;
            if (bar.offsetWidth <= 0) {
                park();
                return;
            }
            const dt = Math.max(0, now - last);
            last = now;
            pose(dt);
            arm();
        };

        const arm = () => {
            cancelClock(clock);
            clock = null;
            if (stoppedRef.current || parked) return;
            // Both reels sleep a stand. The portrait bob is CSS, so it keeps
            // moving while this timer waits.
            if (state.act === 'none' && state.pauseMs > PAUSE_SLEEP_MS && travel.span >= BUBAO_STROLL_MIN_SPAN) {
                const wait = state.pauseMs;
                clock = {
                    purpose: 'pause',
                    kind: 'timeout',
                    id: window.setTimeout(() => onClock(nowMs()), wait),
                };
                return;
            }
            clock = requestClock((now) => onClock(now), 'frame');
        };

        const park = () => {
            if (parked || stoppedRef.current) return;
            const now = nowMs();
            if (state.act === 'none' && state.pauseMs > 0 && travel.span >= BUBAO_STROLL_MIN_SPAN) pose(Math.max(0, now - last));
            last = now;
            parked = true;
            cancelClock(clock);
            clock = null;
        };

        const wake = () => {
            if (stoppedRef.current || !parked) return;
            const next = measureTravel(slot, img, bar);
            // A bar with a box is the workbench the person is looking at.
            // document.visibilityState stays "hidden" in this WebView while
            // the window is on screen. Do not park on it. A zero-width bar
            // (the AI tab's hidden attribute) is the off-screen signal, and
            // ResizeObserver already reports that box.
            if (!next.laidOut) return;
            parked = false;
            travel = next;
            last = nowMs();
            if (state.act === 'none' && travel.span < BUBAO_STROLL_MIN_SPAN && state.pauseMs > 0) pose(16);
            else pose(0);
            arm();
        };

        const applyMeasure = () => {
            const next = measureTravel(slot, img, bar);
            if (!next.laidOut) {
                park();
                return;
            }
            if (parked) {
                wake();
                return;
            }
            const prev = travel.span;
            travel = next;
            if (prev >= BUBAO_STROLL_MIN_SPAN && travel.span < BUBAO_STROLL_MIN_SPAN) {
                pose(16);
                last = nowMs();
            } else {
                pose(0);
            }
            const wantSleep = state.act === 'none' && state.pauseMs > PAUSE_SLEEP_MS && travel.span >= BUBAO_STROLL_MIN_SPAN;
            if (wantSleep !== (clock?.purpose === 'pause')) arm();
        };

        const scheduleMeasure = () => {
            if (measureClock || stoppedRef.current) return;
            measureClock = requestClock(() => {
                measureClock = null;
                if (stoppedRef.current) return;
                applyMeasure();
            }, 'measure');
        };

        pose(0);

        let resize: ResizeObserver | null = null;
        if (typeof ResizeObserver === 'function') {
            resize = new ResizeObserver(scheduleMeasure);
            resize.observe(bar);
            resize.observe(slot);
            const titles = bar.querySelector('.bubao-chat__titles');
            if (titles instanceof HTMLElement) resize.observe(titles);
            for (const sel of BUBAO_STROLL_STOP_SELECTORS) {
                const stop = bar.querySelector(sel);
                if (stop instanceof HTMLElement) resize.observe(stop);
            }
        }

        // Missed the first layout (the cover is still measuring): look again
        // on the next frame and once more shortly after. A bar that already
        // has a box starts now.
        scheduleMeasure();
        const retry = window.setTimeout(scheduleMeasure, 240);
        if (!travel.laidOut) parked = true;
        else arm();

        return () => {
            stoppedRef.current = true;
            cancelClock(clock);
            cancelClock(measureClock);
            window.clearTimeout(retry);
            resize?.disconnect();
        };
        // portrait is read through portraitRef. Restarting this clock when the
        // pack picture arrives would drop her back on the home slot.
    }, [stroll, reel]);

    useLayoutEffect(() => {
        if (!stroll || reel !== 'portrait' || stoppedRef.current) return;
        const img = imgRef.current;
        const next = portraitRef.current;
        if (!img || !next) return;
        // Decode off the walker. Writing img.src here would drop the bitmap
        // that is already on screen, including while the opening stand sleeps.
        commitPicture(img, next, paintedRef.current, framesRef.current, stoppedRef);
    }, [portrait, stroll, reel]);

    if (!stroll) {
        return (
            <img
                className="bubao-chat__avatar"
                data-animated="false"
                data-skin={skin || 'ragdoll'}
                alt=""
                draggable={false}
                src={reel === 'portrait' ? portrait : getPetSkinOption(skin).image}
            />
        );
    }

    return (
        <>
            <span ref={slotRef} className="bubao-chat__avatar bubao-chat__avatar--slot" aria-hidden="true" />
            <span ref={walkerRef} className="bubao-chat__avatar bubao-chat__avatar--walker" aria-hidden="true">
                <img
                    ref={imgRef}
                    className="bubao-chat__avatar--frame"
                    data-testid="bubao-title-pet"
                    data-animated="true"
                    data-skin={skin || 'ragdoll'}
                    data-reel={reel}
                    aria-hidden="true"
                    alt=""
                    draggable={false}
                    src={reel === 'ragdoll' ? bubaoTitleStand : getPetSkinOption(skin).image}
                />
            </span>
        </>
    );
});
